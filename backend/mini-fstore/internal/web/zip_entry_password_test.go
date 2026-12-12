package web

// Seam: the POST /file/key route as miso wires it. A form body carries fileId,
// zipIndex and the password; the minted key is read back from Redis, and the
// request's %+v together with the response carry no password.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/fstore"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/miso"
	"github.com/gin-gonic/gin"
	yeka "github.com/yeka/zip"
)

const formKeyTestPassword = "op3n-sesame"

// keyMintResponse is the response envelope /file/key answers with.
type keyMintResponse struct {
	Error     bool   `json:"error"`
	ErrorCode string `json:"errorCode"`
	Msg       string `json:"msg"`
	Data      string `json:"data"`
}

// keyFormRouteHandler builds /file/key the way RegisterApi does for the POST
// form body.
func keyFormRouteHandler() gin.HandlerFunc {
	decl := miso.HttpPost("/file/key", miso.AutoHandler(
		func(inb *miso.Inbound, req DownloadZipEntryKeyReq) (string, error) {
			return ApiGenZipEntryFileKey(inb, req)
		}))
	return decl.Handler
}

// postKeyForm posts the form to the route and returns the recorder.
func postKeyForm(t *testing.T, engine *gin.Engine, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/file/key", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	engine.ServeHTTP(rr, req)
	return rr
}

func decodeKeyMintResponse(t *testing.T, rr *httptest.ResponseRecorder) keyMintResponse {
	t.Helper()
	var r keyMintResponse
	if err := json.NewDecoder(rr.Body).Decode(&r); err != nil {
		t.Fatalf("failed to decode /file/key response, %v", err)
	}
	return r
}

// seedEncryptedZip stores a one-entry ZipCrypto archive under a new file record
// and returns its file id together with the entry's bytes.
func seedEncryptedZip(t *testing.T) (string, []byte) {
	t.Helper()
	body := []byte("the encrypted entry's bytes")
	fileId := fstore.GenFileId()
	path := fstore.GenStoragePath(fileId)

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create stored zip, %v", err)
	}
	zw := yeka.NewWriter(f)
	h := &yeka.FileHeader{Name: "docs/secret.txt", Method: yeka.Deflate}
	h.SetPassword(formKeyTestPassword)
	h.SetEncryptionMethod(yeka.StandardEncryption)
	w, err := zw.CreateHeader(h)
	if err != nil {
		t.Fatalf("failed to create encrypted zip entry, %v", err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatalf("failed to write encrypted zip entry, %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("failed to close zip writer, %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("failed to close stored zip, %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("failed to stat stored zip, %v", err)
	}
	createFileRecord(t, fileId, "archive.zip", fi.Size())
	return fileId, body
}

func TestPostFileKeyMintsPasswordKeyFromForm(t *testing.T) {
	preTest(t)
	fileId, body := seedEncryptedZip(t)

	engine := gin.New()
	engine.POST("/file/key", keyFormRouteHandler())

	rr := postKeyForm(t, engine, url.Values{
		"fileId":   {fileId},
		"zipIndex": {"0"},
		"password": {formKeyTestPassword},
	})
	if strings.Contains(rr.Body.String(), formKeyTestPassword) {
		t.Fatalf("response echoes the password: %v", rr.Body.String())
	}
	r := decodeKeyMintResponse(t, rr)
	if r.Error {
		t.Fatalf("POST /file/key refused, code: %v, msg: %v", r.ErrorCode, r.Msg)
	}

	rail := miso.EmptyRail()
	ok, cf := fstore.ResolveFileKey(rail, r.Data)
	if !ok {
		t.Fatal("minted key does not resolve")
	}
	if cf.Password != formKeyTestPassword {
		t.Error("payload password does not match the form's password")
	}
	if cf.ZipIndex == nil || *cf.ZipIndex != 0 {
		t.Errorf("zipIndex = %v, want 0", cf.ZipIndex)
	}
	life, err := redis.GetRedis().TTL(rail.Context(), "fstore:file:key:"+r.Data).Result()
	if err != nil {
		t.Fatalf("failed to read key life, %v", err)
	}
	// every key lives thirty minutes; Redis reports whole seconds
	if life <= 30*time.Minute-time.Second || life > 30*time.Minute {
		t.Errorf("key life = %v, want %v", life, 30*time.Minute)
	}

	out := httptest.NewRecorder()
	if err := fstore.DownloadFileKey(rail, out, r.Data); err != nil {
		t.Fatalf("DownloadFileKey returned error, %v", err)
	}
	if string(out.Body.Bytes()) != string(body) {
		t.Errorf("body = %q, want %q", out.Body.Bytes(), body)
	}
	if cd := out.Header().Get("Content-Disposition"); cd != "attachment; filename=secret.txt" {
		t.Errorf("Content-Disposition = %q, want %q", cd, "attachment; filename=secret.txt")
	}
}

func TestPostFileKeyRefusesWrongPassword(t *testing.T) {
	preTest(t)
	fileId, _ := seedEncryptedZip(t)

	engine := gin.New()
	engine.POST("/file/key", keyFormRouteHandler())

	const wrong = "not-the-password"
	rr := postKeyForm(t, engine, url.Values{
		"fileId":   {fileId},
		"zipIndex": {"0"},
		"password": {wrong},
	})
	if strings.Contains(rr.Body.String(), wrong) {
		t.Fatalf("response echoes the password: %v", rr.Body.String())
	}
	r := decodeKeyMintResponse(t, rr)
	if !r.Error || r.ErrorCode != api.ZipEntryBadPassword {
		t.Fatalf("error = %v, code = %q, want %q", r.Error, r.ErrorCode, api.ZipEntryBadPassword)
	}
	if r.Data != "" {
		t.Fatalf("a refused mint returned key %q", r.Data)
	}
}

func TestPostFileKeyRefusesEncryptedEntryWithoutPassword(t *testing.T) {
	preTest(t)
	fileId, _ := seedEncryptedZip(t)

	engine := gin.New()
	engine.POST("/file/key", keyFormRouteHandler())

	rr := postKeyForm(t, engine, url.Values{"fileId": {fileId}, "zipIndex": {"0"}})
	r := decodeKeyMintResponse(t, rr)
	if !r.Error || r.ErrorCode != api.ZipEntryPasswordRequired {
		t.Fatalf("error = %v, code = %q, want %q", r.Error, r.ErrorCode, api.ZipEntryPasswordRequired)
	}
	if r.Data != "" {
		t.Fatalf("a refused mint returned key %q", r.Data)
	}
}

func TestPostFileKeyRefusesMissingZipIndex(t *testing.T) {
	preTest(t)
	fileId, _ := seedEncryptedZip(t)

	engine := gin.New()
	engine.POST("/file/key", keyFormRouteHandler())

	// the route mints entry keys only: without zipIndex it must not fall back
	// to a whole-file key
	rr := postKeyForm(t, engine, url.Values{"fileId": {fileId}, "password": {formKeyTestPassword}})
	r := decodeKeyMintResponse(t, rr)
	if !r.Error || r.ErrorCode != errs.ErrCodeIllegalArgument {
		t.Fatalf("error = %v, code = %q, want %q", r.Error, r.ErrorCode, errs.ErrCodeIllegalArgument)
	}
	if r.Data != "" {
		t.Fatalf("a refused mint returned key %q", r.Data)
	}
}

func TestDownloadZipEntryKeyReqMasksPassword(t *testing.T) {
	req := DownloadZipEntryKeyReq{FileId: "file_1", Password: api.ZipPassword("hunter2")}

	got := fmt.Sprintf("%+v", req)
	if strings.Contains(got, "hunter2") {
		t.Fatalf("formatted request leaks the password: %v", got)
	}
	if !strings.Contains(got, "***") {
		t.Fatalf("formatted request does not mask the password: %v", got)
	}

	rendered, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("failed to marshal the request, %v", err)
	}
	if strings.Contains(string(rendered), "hunter2") {
		t.Fatalf("rendered request leaks the password: %s", rendered)
	}
	if !strings.Contains(string(rendered), `"***"`) {
		t.Fatalf("rendered request does not mask the password: %s", rendered)
	}
}

func TestPostFileKeyLogsNoPassword(t *testing.T) {
	preTest(t)
	fileId, _ := seedEncryptedZip(t)

	var logs bytes.Buffer
	miso.SetLogOutput(&logs)
	t.Cleanup(func() { miso.SetLogOutput(os.Stdout) })

	engine := gin.New()
	engine.POST("/file/key", keyFormRouteHandler())

	rr := postKeyForm(t, engine, url.Values{
		"fileId":   {fileId},
		"zipIndex": {"0"},
		"password": {formKeyTestPassword},
	})
	if r := decodeKeyMintResponse(t, rr); r.Error {
		t.Fatalf("POST /file/key refused, code: %v, msg: %v", r.ErrorCode, r.Msg)
	}

	written := logs.String()
	if !strings.Contains(written, fileId) {
		t.Fatalf("no log line names the file, the request log was not captured: %q", written)
	}
	if strings.Contains(written, formKeyTestPassword) {
		t.Fatalf("a log line carries the password: %q", written)
	}
}
