package fstore

// Seam: encrypted zip entry download for AES archives, and the key minting that
// hands a password to the raw download. The committed AES-256 fixture in
// testdata/ is opened by central-directory index under a password and streamed
// through the HTTP response headers; a wrong or missing password is refused
// before any byte of the entry is readable. ZipCrypto archives are read at the
// same seam in zip_entry_zipcrypto_test.go, against Info-ZIP fixtures.
//
// The second seam in this file is key minting: the password a key carries, and
// the life the mint gives it.

import (
	"bytes"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/miso/middleware/mysql"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/miso"
	yeka "github.com/yeka/zip"
)

const zipTestPassword = "op3n-sesame"

// The AES-256 fixture's entries, in central-directory order.
const (
	aesFixtureTextIndex   = 0
	aesFixtureLargeIndex  = 1
	aesFixtureStoredIndex = 2
)

// aesFixturePath returns the committed AES-256 archive.
func aesFixturePath(t *testing.T) string {
	t.Helper()
	return filepath.Join("testdata", "aes256.zip")
}

// aesFixtureText is the content of the fixture's docs/secret.txt.
func aesFixtureText() []byte { return []byte("the AES entry's bytes") }

// aesFixtureLarge is the content of the fixture's docs/aes-large.bin.
func aesFixtureLarge() []byte {
	return bytes.Repeat([]byte("aes-256 content "), 512)
}

// aesFixtureStored is the content of the fixture's docs/aes-stored.bin.
func aesFixtureStored() []byte {
	return bytes.Repeat([]byte("stored aes-256 content "), 512)
}

// serveZipEntryWithPassword opens the indexed entry under password and streams
// it into a recorder.
func serveZipEntryWithPassword(t *testing.T, path string, index int, password string) (string, *httptest.ResponseRecorder, []byte) {
	t.Helper()
	z, err := openZipEntryDownload(path, index, password)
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

// openZipEntryRefusal opens the indexed entry expecting a refusal, and asserts
// that nothing of the entry is readable afterwards.
func openZipEntryRefusal(t *testing.T, path string, index int, password string, code string) {
	t.Helper()
	z, err := openZipEntryDownload(path, index, password)
	if z != nil {
		t.Fatalf("a refused entry was opened, name: %q", z.Name)
	}
	assertMisoErrCode(t, err, code)
}

func TestZipEntryDownloadStreamsAnEncryptedEntryChunked(t *testing.T) {
	p := aesFixturePath(t)

	name, rr, got := serveZipEntryWithPassword(t, p, aesFixtureTextIndex, zipTestPassword)

	if name != "secret.txt" {
		t.Errorf("entry basename = %q, want %q", name, "secret.txt")
	}
	if !bytes.Equal(got, aesFixtureText()) {
		t.Errorf("body = %q, want %q", got, aesFixtureText())
	}
	if cl := rr.Header().Get("Content-Length"); cl != "" {
		t.Errorf("Content-Length = %q, want empty (chunked)", cl)
	}
	if ar := rr.Header().Get("Accept-Ranges"); ar != "" {
		t.Errorf("Accept-Ranges = %q, want empty", ar)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != "attachment; filename=secret.txt" {
		t.Errorf("Content-Disposition = %q, want %q", cd, "attachment; filename=secret.txt")
	}
	if ct := rr.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
}

// A large deflated AES entry is read correctly through small buffers.
func TestZipEntryDownloadDecryptsAES256(t *testing.T) {
	p := aesFixturePath(t)

	z, err := openZipEntryDownload(p, aesFixtureLargeIndex, zipTestPassword)
	if err != nil {
		t.Fatalf("openZipEntryDownload returned error, %v", err)
	}
	defer z.Close()

	if z.Name != "aes-large.bin" {
		t.Errorf("entry basename = %q, want %q", z.Name, "aes-large.bin")
	}
	var got bytes.Buffer
	if _, err := io.CopyBuffer(&got, z.body, make([]byte, 512)); err != nil {
		t.Fatalf("copying the entry returned error, %v", err)
	}
	if !bytes.Equal(got.Bytes(), aesFixtureLarge()) {
		t.Errorf("body has %d bytes, want the entry's %d", got.Len(), len(aesFixtureLarge()))
	}
}

func TestZipEntryDownloadDecryptsStoredAES256(t *testing.T) {
	p := aesFixturePath(t)

	_, _, got := serveZipEntryWithPassword(t, p, aesFixtureStoredIndex, zipTestPassword)

	if !bytes.Equal(got, aesFixtureStored()) {
		t.Errorf("body has %d bytes, want the entry's %d", len(got), len(aesFixtureStored()))
	}
}

func TestZipEntryDownloadRefusesAESEntryWithoutPassword(t *testing.T) {
	p := aesFixturePath(t)

	for _, c := range []struct {
		name  string
		index int
	}{
		{name: "deflated", index: aesFixtureLargeIndex},
		{name: "stored", index: aesFixtureStoredIndex},
	} {
		t.Run(c.name, func(t *testing.T) {
			openZipEntryRefusal(t, p, c.index, "", api.ZipEntryPasswordRequired)
		})
	}
}

func TestZipEntryDownloadRefusesWrongAESPassword(t *testing.T) {
	p := aesFixturePath(t)

	for _, c := range []struct {
		name  string
		index int
	}{
		{name: "deflated", index: aesFixtureLargeIndex},
		{name: "stored", index: aesFixtureStoredIndex},
	} {
		t.Run(c.name, func(t *testing.T) {
			openZipEntryRefusal(t, p, c.index, "not-the-password", api.ZipEntryBadPassword)
		})
	}
}

func TestZipEntryDownloadIgnoresPasswordForPlainEntry(t *testing.T) {
	p := zipEntryFixturePath(t)

	name, _, body := serveZipEntryWithPassword(t, p, 1, zipTestPassword)

	if name != "dup.txt" {
		t.Errorf("entry basename = %q, want %q", name, "dup.txt")
	}
	if string(body) != "first" {
		t.Errorf("body = %q, want %q", body, "first")
	}
}

// keyLife returns the remaining life of a minted key.
func keyLife(t *testing.T, key string) time.Duration {
	t.Helper()
	d, err := redis.GetRedis().TTL(miso.EmptyRail().Context(), "fstore:file:key:"+key).Result()
	if err != nil {
		t.Fatalf("failed to read key life, %v", err)
	}
	return d
}

// assertKeyLife asserts the life the mint gave a key. Redis reports whole
// seconds, so a second of slack keeps the assertion off the scheduler without
// weakening which life the mint applied.
func assertKeyLife(t *testing.T, key string, want time.Duration) {
	t.Helper()
	if life := keyLife(t, key); life > want || life <= want-time.Second {
		t.Errorf("key life = %v, want %v", life, want)
	}
}

// Every minted key lives thirty minutes, and downloading the entry it serves
// does not extend it.
func TestFileKeyTTLLivesThirtyMinutesForEveryKey(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	aesFileId := seedStoredFixture(t, "aes256.zip")
	plainFileId := seedStoredArchive(t, "archive.zip", func(t *testing.T, path string) {
		writePlainArchiveTo(t, path, []byte("plain bytes"))
	})
	rail := miso.EmptyRail()

	cases := []struct {
		name     string
		mint     func() (string, error)
		download bool
	}{
		{
			name: "entry key with a password",
			mint: func() (string, error) {
				return RandZipEntryFileKey(rail, aesFileId, aesFixtureStoredIndex, api.ZipPassword(zipTestPassword))
			},
			download: true,
		},
		{
			name: "entry key without a password",
			mint: func() (string, error) {
				return RandZipEntryFileKey(rail, plainFileId, 0, api.ZipPassword(zipTestPassword))
			},
			download: true,
		},
		{
			name: "whole-file key",
			mint: func() (string, error) {
				return randFileKey(rail, "archive.zip", plainFileId, nil, "")
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key, err := c.mint()
			if err != nil {
				t.Fatalf("mint returned error, %v", err)
			}
			assertKeyLife(t, key, fileKeyTTL)

			if !c.download {
				return
			}

			// a fresh key cannot show an extension inside one second, so give it
			// less life first: a refresh anywhere in the download would restore it
			const shortened = 20 * time.Minute
			if err := redis.GetRedis().Expire(rail.Context(), "fstore:file:key:"+key, shortened).Err(); err != nil {
				t.Fatalf("failed to shorten the key, %v", err)
			}
			before := keyLife(t, key)
			if err := DownloadFileKey(rail, httptest.NewRecorder(), key); err != nil {
				t.Fatalf("DownloadFileKey returned error, %v", err)
			}
			if after := keyLife(t, key); after > before {
				t.Errorf("an entry download extended the key's life, %v -> %v", before, after)
			}
		})
	}
}

// seedStoredArchive stores an archive built by build under a new file record and
// returns its file id.
func seedStoredArchive(t *testing.T, name string, build func(t *testing.T, path string)) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	build(t, p)
	content, err := os.ReadFile(p)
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
	return fileId
}

// seedStoredFixture stores a committed fixture archive under a new file record
// and returns its file id.
func seedStoredFixture(t *testing.T, fixture string) string {
	t.Helper()
	return seedStoredArchive(t, fixture, func(t *testing.T, path string) {
		if err := copyFile(filepath.Join("testdata", fixture), path); err != nil {
			t.Fatalf("failed to copy the fixture, %v", err)
		}
	})
}

func copyFile(src string, dst string) error {
	content, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, content, 0o644)
}

// writePlainArchiveTo writes a one-entry plain archive at path.
func writePlainArchiveTo(t *testing.T, path string, body []byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create test zip, %v", err)
	}
	zw := yeka.NewWriter(f)
	w, err := zw.Create("docs/plain.txt")
	if err != nil {
		t.Fatalf("failed to create zip entry, %v", err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatalf("failed to write zip entry, %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("failed to close zip writer, %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("failed to close test zip, %v", err)
	}
}

func TestRandZipEntryFileKeyStoresPasswordForEncryptedEntry(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredFixture(t, "zipcrypto-stored.zip")
	rail := miso.EmptyRail()

	key, err := RandZipEntryFileKey(rail, fileId, zipFixtureBigIndex, api.ZipPassword(zipFixturePassword))
	if err != nil {
		t.Fatalf("RandZipEntryFileKey returned error, %v", err)
	}
	ok, cf := ResolveFileKey(rail, key)
	if !ok {
		t.Fatal("minted key does not resolve")
	}
	if cf.Password != zipFixturePassword {
		t.Error("payload password does not match the minted password")
	}
	if cf.ZipIndex == nil || *cf.ZipIndex != zipFixtureBigIndex {
		t.Errorf("zipIndex = %v, want %d", cf.ZipIndex, zipFixtureBigIndex)
	}

	rr := httptest.NewRecorder()
	if err := DownloadFileKey(rail, rr, key); err != nil {
		t.Fatalf("DownloadFileKey returned error, %v", err)
	}
	if !bytes.Equal(rr.Body.Bytes(), zipFixtureBig()) {
		t.Errorf("body has %d bytes, want the entry's %d", rr.Body.Len(), len(zipFixtureBig()))
	}
	if cl := rr.Header().Get("Content-Length"); cl != "" {
		t.Errorf("Content-Length = %q, want empty (chunked)", cl)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != "attachment; filename=big.bin" {
		t.Errorf("Content-Disposition = %q, want %q", cd, "attachment; filename=big.bin")
	}
}

func TestRandZipEntryFileKeyKeepsPasswordOffPlainEntryKeys(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredArchive(t, "archive.zip", func(t *testing.T, path string) {
		writePlainArchiveTo(t, path, []byte("plain bytes"))
	})
	rail := miso.EmptyRail()

	key, err := RandZipEntryFileKey(rail, fileId, 0, api.ZipPassword(zipTestPassword))
	if err != nil {
		t.Fatalf("RandZipEntryFileKey returned error, %v", err)
	}
	ok, cf := ResolveFileKey(rail, key)
	if !ok {
		t.Fatal("minted key does not resolve")
	}
	if cf.Password != "" {
		t.Errorf("a plain entry's key carries password %q, want none", cf.Password)
	}

	rr := httptest.NewRecorder()
	if err := DownloadFileKey(rail, rr, key); err != nil {
		t.Fatalf("DownloadFileKey returned error, %v", err)
	}
	if got := rr.Body.String(); got != "plain bytes" {
		t.Errorf("body = %q, want %q", got, "plain bytes")
	}
}

func TestRandZipEntryFileKeyRefusesWrongAESPassword(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredFixture(t, "aes256.zip")

	key, err := RandZipEntryFileKey(miso.EmptyRail(), fileId, aesFixtureStoredIndex, "not-the-password")
	if key != "" {
		t.Fatalf("a wrong password minted key %q, want none", key)
	}
	assertMisoErrCode(t, err, api.ZipEntryBadPassword)
}

func TestRandZipEntryFileKeyRefusesAESEntryWithoutPassword(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredFixture(t, "aes256.zip")

	key, err := RandZipEntryFileKey(miso.EmptyRail(), fileId, aesFixtureStoredIndex, "")
	if key != "" {
		t.Fatalf("an encrypted entry minted key %q without a password, want none", key)
	}
	assertMisoErrCode(t, err, api.ZipEntryPasswordRequired)
}
