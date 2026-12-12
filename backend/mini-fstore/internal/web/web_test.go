package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/mini-fstore/internal/fstore"
	"github.com/curtisnewbie/miso/middleware/dbquery"
	"github.com/curtisnewbie/miso/middleware/mysql"
	"github.com/curtisnewbie/miso/middleware/rabbit"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/miso"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func preTest(t *testing.T) {
	t.Helper()
	c := miso.EmptyRail()
	ag := []string{"configFile=../../conf.yml"}
	miso.DefaultReadConfig(ag, c)
	miso.ConfigureLogging()
	miso.SetProp(config.PropStorageDir, t.TempDir())
	miso.SetProp(config.PropTrashDir, t.TempDir())
	if err := mysql.InitMySQLFromProp(c); err != nil {
		t.Fatal(err)
	}
	if _, err := redis.InitRedisFromProp(c); err != nil {
		t.Fatal(err)
	}
	if err := rabbit.StartRabbitMqClient(c); err != nil {
		t.Fatal(err)
	}
}

// statusRecorder records explicit status writes and body bytes separately, so a
// status change after the body started stays visible.
type statusRecorder struct {
	header http.Header
	status []int
	body   bytes.Buffer
}

func newStatusRecorder() *statusRecorder {
	return &statusRecorder{header: http.Header{}}
}

func (r *statusRecorder) Header() http.Header { return r.header }

func (r *statusRecorder) WriteHeader(code int) { r.status = append(r.status, code) }

func (r *statusRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

func createFileRecord(t *testing.T, fileId, name string, size int64) {
	t.Helper()
	if err := fstore.CreateFileRec(miso.EmptyRail(), fstore.CreateFile{
		FileId: fileId,
		Name:   name,
		Size:   size,
	}); err != nil {
		t.Fatalf("failed to create file record, %v", err)
	}
	t.Cleanup(func() {
		mysql.GetMySQL().Exec("delete from file where file_id = ?", fileId)
	})
}

func TestBundleDownloadUnknownKeyReturnsNotFound(t *testing.T) {
	preTest(t)

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/file/bundle?key=unknown-bundle-key", nil)

	downloadBundle(miso.EmptyRail(), rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusNotFound)
	}
	if rr.Body.Len() != 0 {
		t.Errorf("body has %d bytes, want none", rr.Body.Len())
	}
}

func TestBundleDownloadMidStreamFailureDoesNotChangeStatus(t *testing.T) {
	preTest(t)

	fileId := fstore.GenFileId()
	// a directory at the storage path passes the stat check, then fails while
	// its bytes are read, i.e. after the archive body has started
	if err := os.MkdirAll(fstore.GenStoragePath(fileId), os.ModePerm); err != nil {
		t.Fatalf("failed to create storage path, %v", err)
	}
	createFileRecord(t, fileId, "broken.bin", 10)

	key, err := fstore.RandBundleKey(miso.EmptyRail(), "dir", []api.BundleItem{
		{FileId: fileId, Name: "broken.bin"},
	})
	if err != nil {
		t.Fatalf("RandBundleKey returned error, %v", err)
	}

	w := newStatusRecorder()
	req := httptest.NewRequest(http.MethodGet, "/file/bundle?key="+url.QueryEscape(key), nil)

	downloadBundle(miso.EmptyRail(), w, req)

	if len(w.status) != 0 {
		t.Fatalf("handler wrote status %v after the body started, want none", w.status)
	}
	if w.body.Len() == 0 {
		t.Fatal("expected body bytes before the mid-stream failure")
	}
}

func TestBundleDownloadSkipsMissingStoredBytes(t *testing.T) {
	preTest(t)

	// no bytes are written for this id, so the entry is skipped instead of
	// failing the whole archive
	fileId := fstore.GenFileId()
	createFileRecord(t, fileId, "missing.bin", 10)

	key, err := fstore.RandBundleKey(miso.EmptyRail(), "dir", []api.BundleItem{
		{FileId: fileId, Name: "missing.bin"},
	})
	if err != nil {
		t.Fatalf("RandBundleKey returned error, %v", err)
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/file/bundle?key="+url.QueryEscape(key), nil)

	downloadBundle(miso.EmptyRail(), rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusOK)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type = %q, want %q", ct, "application/zip")
	}

	zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
	if err != nil {
		t.Fatalf("response body is not a readable zip, %v", err)
	}
	if len(zr.File) != 0 {
		t.Fatalf("archive has %d entries, want 0", len(zr.File))
	}
}

// Seam: the /file/key route as miso wires it. The query string is bound into
// DownloadFileReq by the route handler, and the minted key is read back from
// Redis, so the zipIndex binding is asserted through the endpoint.
func TestGenFileKeyBindsZipIndexQuery(t *testing.T) {
	preTest(t)
	fileId := seedStoredZipForKeyMint(t)

	// the whole-file mint checks existence through dbquery's primary DB, which
	// the mysql bootstrap registers; this package's preTest connects directly
	dbquery.ImplGetPrimaryDBFunc(func() *gorm.DB { return mysql.GetMySQL() })

	engine := gin.New()
	engine.GET("/file/key", keyMintRouteHandler())
	srv := httptest.NewServer(engine)
	defer srv.Close()

	t.Run("zipIndex scopes the key to that entry", func(t *testing.T) {
		key := requestFileKey(t, srv.URL, url.Values{"fileId": {fileId}, "zipIndex": {"2"}})

		ok, cf := fstore.ResolveFileKey(miso.EmptyRail(), key)
		if !ok {
			t.Fatal("minted key does not resolve")
		}
		if cf.ZipIndex == nil {
			t.Fatal("key minted from a zipIndex query carries no index")
		}
		if *cf.ZipIndex != 2 {
			t.Fatalf("zipIndex = %d, want 2", *cf.ZipIndex)
		}
		if cf.Name != "dup.txt" {
			t.Fatalf("name = %q, want the entry basename %q", cf.Name, "dup.txt")
		}
		if cf.FileId != fileId {
			t.Fatalf("fileId = %q, want %q", cf.FileId, fileId)
		}
	})

	t.Run("absent zipIndex mints a whole-file key", func(t *testing.T) {
		key := requestFileKey(t, srv.URL, url.Values{"fileId": {fileId}, "filename": {"archive.zip"}})

		ok, cf := fstore.ResolveFileKey(miso.EmptyRail(), key)
		if !ok {
			t.Fatal("minted key does not resolve")
		}
		if cf.ZipIndex != nil {
			t.Fatalf("whole-file key carries zipIndex %d, want none", *cf.ZipIndex)
		}
		if cf.Name != "archive.zip" {
			t.Fatalf("name = %q, want %q", cf.Name, "archive.zip")
		}
	})
}

// keyMintRouteHandler builds /file/key the way RegisterApi does: miso binds the
// query into DownloadFileReq and calls the key-mint handler.
func keyMintRouteHandler() gin.HandlerFunc {
	decl := miso.HttpGet("/file/key", miso.AutoHandler(
		func(inb *miso.Inbound, req DownloadFileReq) (string, error) {
			return ApiGenFileKey(inb, req)
		}))
	return decl.Handler
}

// seedStoredZipForKeyMint stores a two-duplicate zip archive under a new file
// record and returns its file id.
func seedStoredZipForKeyMint(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range []struct {
		name string
		body string
	}{
		{name: "docs/"},
		{name: "dup.txt", body: "first"},
		{name: "dup.txt", body: "second"},
	} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name})
		if err != nil {
			t.Fatalf("failed to create zip entry %q, %v", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("failed to write zip entry %q, %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("failed to close zip writer, %v", err)
	}

	fileId := fstore.GenFileId()
	if err := os.WriteFile(fstore.GenStoragePath(fileId), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("failed to write stored zip, %v", err)
	}
	createFileRecord(t, fileId, "archive.zip", int64(buf.Len()))
	return fileId
}

// requestFileKey calls /file/key with the query and returns the minted key.
func requestFileKey(t *testing.T, baseUrl string, q url.Values) string {
	t.Helper()
	resp, err := http.Get(baseUrl + "/file/key?" + q.Encode())
	if err != nil {
		t.Fatalf("failed to call /file/key, %v", err)
	}
	defer resp.Body.Close()

	var r struct {
		Error     bool   `json:"error"`
		ErrorCode string `json:"errorCode"`
		Msg       string `json:"msg"`
		Data      string `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatalf("failed to decode /file/key response, %v", err)
	}
	if r.Error {
		t.Fatalf("/file/key refused, code: %v, msg: %v", r.ErrorCode, r.Msg)
	}
	return r.Data
}
