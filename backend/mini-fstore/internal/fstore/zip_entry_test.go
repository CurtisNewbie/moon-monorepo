package fstore

// Seam: real-zip entry download. A real zip archive written to a temp dir is
// read by central-directory index, and the opened entry is served through the
// HTTP response headers.

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/middleware/mysql"
	"github.com/curtisnewbie/miso/miso"
)

// seedStoredZip stores a real zip archive under a new file record and returns
// its file id and bytes.
func seedStoredZip(t *testing.T, name string) (string, []byte) {
	t.Helper()
	content, err := os.ReadFile(zipEntryFixturePath(t))
	if err != nil {
		t.Fatalf("failed to read test zip, %v", err)
	}
	fileId := GenFileId()
	if err := os.WriteFile(GenStoragePath(fileId), content, 0o644); err != nil {
		t.Fatalf("failed to write stored zip, %v", err)
	}
	if err := CreateFileRec(miso.EmptyRail(), CreateFile{
		FileId: fileId,
		Name:   name,
		Size:   int64(len(content)),
	}); err != nil {
		t.Fatalf("failed to create file record, %v", err)
	}
	t.Cleanup(func() {
		mysql.GetMySQL().Exec("delete from file where file_id = ?", fileId)
	})
	return fileId, content
}

type zipEntryFixture struct {
	Name string
	Body []byte
}

// writeZipEntryFixture writes an archive whose entry order is the slice order,
// i.e. index i is fixture i.
func writeZipEntryFixture(t *testing.T, entries []zipEntryFixture) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "archive.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("failed to create test zip, %v", err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.Name})
		if err != nil {
			t.Fatalf("failed to create zip entry %q, %v", e.Name, err)
		}
		if _, err := w.Write(e.Body); err != nil {
			t.Fatalf("failed to write zip entry %q, %v", e.Name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("failed to close zip writer, %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("failed to close test zip, %v", err)
	}
	return p
}

// patchZipMethod rewrites the compression method in the first local header and
// the first central-directory header, producing an archive whose entry names a
// method no decompressor implements.
func patchZipMethod(t *testing.T, path string, method uint16) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read test zip, %v", err)
	}
	local := []byte("PK\x03\x04")
	if !bytes.HasPrefix(b, local) {
		t.Fatal("test zip does not start with a local file header")
	}
	binary.LittleEndian.PutUint16(b[8:10], method)

	i := bytes.Index(b, []byte("PK\x01\x02"))
	if i < 0 {
		t.Fatal("test zip has no central directory header")
	}
	binary.LittleEndian.PutUint16(b[i+10:i+12], method)

	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("failed to write patched test zip, %v", err)
	}
}

// serveZipEntry opens the indexed entry and streams it into a recorder.
func serveZipEntry(t *testing.T, path string, index int) (string, *httptest.ResponseRecorder, []byte) {
	t.Helper()
	z, err := openZipEntryDownload(path, index, "")
	if err != nil {
		t.Fatalf("openZipEntryDownload(index=%d) returned error, %v", index, err)
	}
	defer z.Close()

	rr := httptest.NewRecorder()
	if err := streamZipEntryDownload(rr, z); err != nil {
		t.Fatalf("streamZipEntryDownload returned error, %v", err)
	}
	return z.Name, rr, rr.Body.Bytes()
}

func zipEntryFixturePath(t *testing.T) string {
	t.Helper()
	return writeZipEntryFixture(t, []zipEntryFixture{
		{Name: "docs/"},
		{Name: "dup.txt", Body: []byte("first")},
		{Name: "dup.txt", Body: []byte("second")},
		{Name: "we\"ird\r\nname.txt", Body: []byte("crafted")},
		{Name: "blob.bin", Body: []byte{0x00, 0x01, 0xff}},
	})
}

func TestZipEntryDownloadServesIndexedEntry(t *testing.T) {
	p := zipEntryFixturePath(t)

	name, rr, body := serveZipEntry(t, p, 1)

	if name != "dup.txt" {
		t.Errorf("entry basename = %q, want %q", name, "dup.txt")
	}
	if string(body) != "first" {
		t.Errorf("body = %q, want %q", body, "first")
	}
	if cl := rr.Header().Get("Content-Length"); cl != "" {
		t.Errorf("Content-Length = %q, want empty (chunked)", cl)
	}
	if ar := rr.Header().Get("Accept-Ranges"); ar != "" {
		t.Errorf("Accept-Ranges = %q, want empty", ar)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != `attachment; filename=dup.txt` {
		t.Errorf("Content-Disposition = %q, want %q", cd, `attachment; filename=dup.txt`)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
}

func TestZipEntryDownloadDuplicatesKeepTheirOwnBytes(t *testing.T) {
	p := zipEntryFixturePath(t)

	for _, c := range []struct {
		index int
		want  string
	}{
		{index: 1, want: "first"},
		{index: 2, want: "second"},
	} {
		_, _, body := serveZipEntry(t, p, c.index)
		if string(body) != c.want {
			t.Errorf("index %d body = %q, want %q", c.index, body, c.want)
		}
	}
}

func TestZipEntryDownloadBinaryEntry(t *testing.T) {
	p := zipEntryFixturePath(t)

	name, rr, body := serveZipEntry(t, p, 4)

	if name != "blob.bin" {
		t.Errorf("entry basename = %q, want %q", name, "blob.bin")
	}
	if !bytes.Equal(body, []byte{0x00, 0x01, 0xff}) {
		t.Errorf("body = %v, want [0 1 255]", body)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/octet-stream")
	}
}

func TestZipEntryDownloadCraftedNameCannotBreakHeaders(t *testing.T) {
	p := zipEntryFixturePath(t)

	_, rr, body := serveZipEntry(t, p, 3)

	if string(body) != "crafted" {
		t.Errorf("body = %q, want %q", body, "crafted")
	}
	cd := rr.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="`) || !strings.HasSuffix(cd, `"`) {
		t.Errorf("Content-Disposition = %q, want a quoted attachment filename", cd)
	}
	if strings.ContainsAny(cd, "\r\n") {
		t.Errorf("Content-Disposition contains a line break: %q", cd)
	}
	if want := `attachment; filename="we\"ird__name.txt"`; cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
}

// patchZipEncrypted sets the encryption flag in the first local header and the
// first central-directory header, producing an archive that claims a ZipCrypto
// entry. Its bytes stay plaintext, but nothing may read them.
func patchZipEncrypted(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read test zip, %v", err)
	}
	if !bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		t.Fatal("test zip does not start with a local file header")
	}
	binary.LittleEndian.PutUint16(b[6:8], 0x1)

	i := bytes.Index(b, []byte("PK\x01\x02"))
	if i < 0 {
		t.Fatal("test zip has no central directory header")
	}
	binary.LittleEndian.PutUint16(b[i+8:i+10], 0x1)

	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("failed to write patched test zip, %v", err)
	}
}

func TestZipEntryDownloadRefusesFolder(t *testing.T) {
	p := zipEntryFixturePath(t)

	_, err := openZipEntryDownload(p, 0, "")
	assertMisoErrCode(t, err, api.ZipEntryNotFound)
}

func TestZipEntryDownloadRefusesEntryWithoutAName(t *testing.T) {
	p := writeZipEntryFixture(t, []zipEntryFixture{{Name: "", Body: []byte("x")}})

	_, err := openZipEntryDownload(p, 0, "")
	assertMisoErrCode(t, err, api.ZipEntryNotFound)
}

func TestZipEntryDownloadRefusesOutOfRangeIndex(t *testing.T) {
	p := zipEntryFixturePath(t)

	for _, index := range []int{-1, 5, 99} {
		_, err := openZipEntryDownload(p, index, "")
		assertMisoErrCode(t, err, api.ZipEntryNotFound)
	}
}

func TestZipEntryDownloadRefusesNonZip(t *testing.T) {
	p := writeTestFile(t, "not a zip archive, just bytes")

	_, err := openZipEntryDownload(p, 0, "")
	assertMisoErrCode(t, err, api.IllegalFormat)
}

func TestZipEntryDownloadRefusesUnsupportedCompression(t *testing.T) {
	p := writeZipEntryFixture(t, []zipEntryFixture{
		{Name: "a.txt", Body: []byte("hello")},
	})
	patchZipMethod(t, p, 12)

	_, err := openZipEntryDownload(p, 0, "")
	assertMisoErrCode(t, err, api.IllegalFormat)
}

// Seam: key minting. A key stores either the whole file or one entry of it,
// and the raw endpoint serves whatever the key names.
func TestRandZipEntryFileKey(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId, archive := seedStoredZip(t, "archive.zip")
	rail := miso.EmptyRail()

	t.Run("valid index stores the entry index and basename", func(t *testing.T) {
		key, err := RandZipEntryFileKey(rail, fileId, 2, "")
		if err != nil {
			t.Fatalf("RandZipEntryFileKey returned error, %v", err)
		}
		if key == "" {
			t.Fatal("expected a key")
		}
		ok, cf := ResolveFileKey(rail, key)
		if !ok {
			t.Fatal("minted key does not resolve")
		}
		if cf.ZipIndex == nil || *cf.ZipIndex != 2 {
			t.Fatalf("zipIndex = %v, want 2", cf.ZipIndex)
		}
		if cf.Name != "dup.txt" {
			t.Fatalf("name = %q, want %q", cf.Name, "dup.txt")
		}
		if cf.FileId != fileId {
			t.Fatalf("fileId = %q, want %q", cf.FileId, fileId)
		}
	})

	t.Run("whole-file key carries no index", func(t *testing.T) {
		key, err := randFileKey(rail, "archive.zip", fileId, nil, "")
		if err != nil {
			t.Fatalf("randFileKey returned error, %v", err)
		}
		ok, cf := ResolveFileKey(rail, key)
		if !ok {
			t.Fatal("minted key does not resolve")
		}
		if cf.ZipIndex != nil {
			t.Fatalf("whole-file key carries zipIndex %v, want none", *cf.ZipIndex)
		}
	})

	t.Run("out-of-range index is refused", func(t *testing.T) {
		for _, index := range []int{-1, 99} {
			key, err := RandZipEntryFileKey(rail, fileId, index, "")
			if key != "" {
				t.Errorf("index %d minted key %q, want none", index, key)
			}
			assertMisoErrCode(t, err, api.ZipEntryNotFound)
		}
	})

	t.Run("folder index is refused", func(t *testing.T) {
		key, err := RandZipEntryFileKey(rail, fileId, 0, "")
		if key != "" {
			t.Errorf("folder index minted key %q, want none", key)
		}
		assertMisoErrCode(t, err, api.ZipEntryNotFound)
	})

	t.Run("deleted file is refused as not found", func(t *testing.T) {
		deletedId, _ := seedStoredZip(t, "deleted.zip")
		if err := mysql.GetMySQL().Exec("update file set status = ? where file_id = ?",
			api.FileStatusLogicDel, deletedId).Error; err != nil {
			t.Fatalf("failed to mark the file deleted, %v", err)
		}
		key, err := RandZipEntryFileKey(rail, deletedId, 1, "")
		if key != "" {
			t.Errorf("a deleted file minted key %q, want none", key)
		}
		assertMisoErrCode(t, err, api.FileNotFound)
	})

	t.Run("entry key downloads only that entry", func(t *testing.T) {
		for _, c := range []struct {
			index int
			want  string
		}{
			{index: 1, want: "first"},
			{index: 2, want: "second"},
		} {
			key, err := RandZipEntryFileKey(rail, fileId, c.index, "")
			if err != nil {
				t.Fatalf("RandZipEntryFileKey(index=%d) returned error, %v", c.index, err)
			}
			rr := httptest.NewRecorder()
			if err := DownloadFileKey(rail, rr, key); err != nil {
				t.Fatalf("DownloadFileKey returned error, %v", err)
			}
			if got := rr.Body.String(); got != c.want {
				t.Errorf("index %d body = %q, want %q", c.index, got, c.want)
			}
			if cl := rr.Header().Get("Content-Length"); cl != "" {
				t.Errorf("index %d Content-Length = %q, want empty", c.index, cl)
			}
			if cd := rr.Header().Get("Content-Disposition"); cd != "attachment; filename=dup.txt" {
				t.Errorf("index %d Content-Disposition = %q, want %q", c.index, cd, "attachment; filename=dup.txt")
			}
			if ct := rr.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Errorf("index %d Content-Type = %q, want %q", c.index, ct, "text/plain; charset=utf-8")
			}
		}
	})

	t.Run("whole-file key still serves the whole file", func(t *testing.T) {
		key, err := randFileKey(rail, "archive.zip", fileId, nil, "")
		if err != nil {
			t.Fatalf("randFileKey returned error, %v", err)
		}
		rr := httptest.NewRecorder()
		if err := DownloadFileKey(rail, rr, key); err != nil {
			t.Fatalf("DownloadFileKey returned error, %v", err)
		}
		if !bytes.Equal(rr.Body.Bytes(), archive) {
			t.Errorf("body has %d bytes, want the stored archive's %d", rr.Body.Len(), len(archive))
		}
		if cl := rr.Header().Get("Content-Length"); cl != strconv.Itoa(len(archive)) {
			t.Errorf("Content-Length = %q, want %q", cl, strconv.Itoa(len(archive)))
		}
		if cd := rr.Header().Get("Content-Disposition"); cd != `attachment; filename="archive.zip"` {
			t.Errorf("Content-Disposition = %q, want %q", cd, `attachment; filename="archive.zip"`)
		}
	})

	t.Run("stream endpoint refuses an entry key", func(t *testing.T) {
		key, err := RandZipEntryFileKey(rail, fileId, 1, "")
		if err != nil {
			t.Fatalf("RandZipEntryFileKey returned error, %v", err)
		}
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/file/stream", nil)
		err = StreamFileKey(rail, rr, req, key)
		if err == nil {
			t.Fatal("StreamFileKey accepted an entry key, want an error")
		}
		assertMisoErrCode(t, err, errs.ErrCodeIllegalArgument)
		if rr.Body.Len() != 0 {
			t.Fatalf("stream wrote %d body bytes, want none", rr.Body.Len())
		}
	})
}
