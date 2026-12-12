package api

// Seam: the mini-fstore client the vfm mint calls. An entry key is minted by a
// form POST under /file/key, whose body carries fileId, zipIndex and, only when
// there is one, the password. The password therefore reaches no URL.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/curtisnewbie/miso/miso"
	misojson "github.com/curtisnewbie/miso/util/json"
)

// receivedRequest is what the fake mini-fstore saw.
type receivedRequest struct {
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	Form        url.Values
}

// stubFstore answers /file/key with a key and records the request.
func stubFstore(t *testing.T, key string) (*httptest.Server, *receivedRequest) {
	t.Helper()
	got := &receivedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("failed to parse form, %v", err)
		}
		got.Method = r.Method
		got.Path = r.URL.Path
		got.RawQuery = r.URL.RawQuery
		got.ContentType = r.Header.Get("Content-Type")
		got.Form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"error":false,"data":%q}`, key)
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("failed to parse stub url, %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("failed to read stub port, %v", err)
	}
	miso.SetProp(miso.PropAppName, "test")
	miso.SetProp("client.addr.fstore.host", u.Hostname())
	miso.SetProp("client.addr.fstore.port", port)
	return srv, got
}

func TestGenZipEntryFileKeySendsPasswordInFormBody(t *testing.T) {
	_, got := stubFstore(t, "entry-key")

	key, err := GenZipEntryFileKey(miso.EmptyRail(), "file_1", 3, ZipPassword("hunter2"))
	if err != nil {
		t.Fatalf("GenZipEntryFileKey returned error, %v", err)
	}
	if key != "entry-key" {
		t.Errorf("key = %q, want %q", key, "entry-key")
	}
	if got.Method != http.MethodPost {
		t.Errorf("method = %q, want POST", got.Method)
	}
	if got.Path != "/file/key" {
		t.Errorf("path = %q, want %q", got.Path, "/file/key")
	}
	if got.RawQuery != "" {
		t.Errorf("query = %q, want empty", got.RawQuery)
	}
	if got.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want a urlencoded form", got.ContentType)
	}
	if got.Form.Get("fileId") != "file_1" {
		t.Errorf("form fileId = %q, want %q", got.Form.Get("fileId"), "file_1")
	}
	if got.Form.Get("zipIndex") != "3" {
		t.Errorf("form zipIndex = %q, want %q", got.Form.Get("zipIndex"), "3")
	}
	if got.Form.Get("password") != "hunter2" {
		t.Errorf("form password = %q, want the minted password", got.Form.Get("password"))
	}
}

func TestGenZipEntryFileKeySendsPasswordlessKeyAsFormPost(t *testing.T) {
	_, got := stubFstore(t, "entry-key")

	key, err := GenZipEntryFileKey(miso.EmptyRail(), "file_1", 3, "")
	if err != nil {
		t.Fatalf("GenZipEntryFileKey returned error, %v", err)
	}
	if key != "entry-key" {
		t.Errorf("key = %q, want %q", key, "entry-key")
	}
	if got.Method != http.MethodPost {
		t.Errorf("method = %q, want POST", got.Method)
	}
	if got.RawQuery != "" {
		t.Errorf("query = %q, want empty", got.RawQuery)
	}
	if got.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want a urlencoded form", got.ContentType)
	}
	if got.Form.Get("fileId") != "file_1" {
		t.Errorf("form fileId = %q, want %q", got.Form.Get("fileId"), "file_1")
	}
	if got.Form.Get("zipIndex") != "3" {
		t.Errorf("form zipIndex = %q, want %q", got.Form.Get("zipIndex"), "3")
	}
	if got.Form.Has("password") {
		t.Errorf("form = %v, want no password field", got.Form)
	}
}

func TestZipPasswordMasksValueWhenFormatted(t *testing.T) {
	p := ZipPassword("hunter2")

	structJSON, err := json.Marshal(struct {
		Password ZipPassword `json:"password"`
	}{Password: p})
	if err != nil {
		t.Fatalf("failed to marshal the request, %v", err)
	}
	valueJSON, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("failed to marshal the password, %v", err)
	}
	misoJSON, err := misojson.WriteJson(struct {
		Password ZipPassword `json:"password"`
	}{Password: p})
	if err != nil {
		t.Fatalf("failed to write the request as json, %v", err)
	}

	for _, c := range []struct {
		name string
		got  string
	}{
		{name: "value", got: fmt.Sprintf("%v", p)},
		{name: "plus value", got: fmt.Sprintf("%+v", p)},
		{name: "string", got: fmt.Sprintf("%s", p)},
		{name: "struct", got: fmt.Sprintf("%+v", struct {
			Password ZipPassword `form:"password"`
		}{Password: p})},
		{name: "marshalled struct", got: string(structJSON)},
		{name: "marshalled value", got: string(valueJSON)},
		{name: "miso json", got: string(misoJSON)},
	} {
		if strings.Contains(c.got, "hunter2") || !strings.Contains(c.got, "***") {
			t.Errorf("%s = %q, want the mask", c.name, c.got)
		}
	}
}
