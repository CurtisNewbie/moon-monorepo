package fstore

// Seam: the entry reader for ZipCrypto archives. Real Info-ZIP archives from
// testdata/ are opened by central-directory index under their password, and the
// entry is read through the same opener and stream the download uses. The
// header check byte is what refuses a wrong password before any body byte, and
// the entry's CRC is what ends a stream whose password happened to pass it.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/miso/miso"
	yeka "github.com/yeka/zip"
)

const (
	zipFixturePassword = "zip-fixture-pass"

	// zipFixtureBigIndex and zipFixtureSmallIndex are the fixture archives'
	// central-directory positions.
	zipFixtureBigIndex   = 0
	zipFixtureSmallIndex = 1
)

// zipFixtureBig is the content of big.bin in both fixture archives.
func zipFixtureBig() []byte {
	return bytes.Repeat([]byte("0123456789abcdef"), 4096)
}

// zipFixtureSmall is the content of small.txt in both fixture archives.
func zipFixtureSmall() []byte {
	return []byte("zipcrypto fixture small entry\n")
}

// zipFixturePath returns the committed Info-ZIP archive of the given kind.
func zipFixturePath(t *testing.T, kind string) string {
	t.Helper()
	return filepath.Join("testdata", "zipcrypto-"+kind+".zip")
}

func TestZipEntryZipCryptoReadsInfoZipFixtures(t *testing.T) {
	cases := []struct {
		kind  string
		name  string
		index int
		want  []byte
	}{
		{kind: "stored", name: "big.bin", index: zipFixtureBigIndex, want: zipFixtureBig()},
		{kind: "stored", name: "small.txt", index: zipFixtureSmallIndex, want: zipFixtureSmall()},
		{kind: "deflated", name: "big.bin", index: zipFixtureBigIndex, want: zipFixtureBig()},
		{kind: "deflated", name: "small.txt", index: zipFixtureSmallIndex, want: zipFixtureSmall()},
	}

	for _, c := range cases {
		t.Run(c.kind+"/"+c.name, func(t *testing.T) {
			path := zipFixturePath(t, c.kind)

			z, err := openZipEntryDownload(path, c.index, zipFixturePassword)
			if err != nil {
				t.Fatalf("openZipEntryDownload returned error, %v", err)
			}
			defer z.Close()
			if !z.Encrypted {
				t.Errorf("entry is not marked encrypted")
			}

			got, err := io.ReadAll(z.body)
			if err != nil {
				t.Fatalf("reading the entry returned error, %v", err)
			}
			if !bytes.Equal(got, c.want) {
				t.Errorf("body has %d bytes, want the fixture's %d", len(got), len(c.want))
			}
		})
	}
}

// A wrong password is refused on a stored entry too: the header check byte is
// the only cheap proof, and it refuses before any body byte exists.
func TestZipEntryZipCryptoRefusesWrongPasswordOnStoredEntries(t *testing.T) {
	for _, kind := range []string{"stored", "deflated"} {
		t.Run(kind, func(t *testing.T) {
			path := zipFixturePath(t, kind)

			z, err := openZipEntryDownload(path, zipFixtureBigIndex, "not-the-password")
			if z != nil {
				t.Fatalf("a wrong password opened entry %q", z.Name)
			}
			assertMisoErrCode(t, err, api.ZipEntryBadPassword)

			z, err = openZipEntryDownload(path, zipFixtureBigIndex, "")
			if z != nil {
				t.Fatalf("a missing password opened entry %q", z.Name)
			}
			assertMisoErrCode(t, err, api.ZipEntryPasswordRequired)
		})
	}
}

// The stored entry's data region is ciphertext; the reader never hands those
// bytes out as a download body.
func TestZipEntryZipCryptoStoredEntryNeverServesCiphertext(t *testing.T) {
	path := zipFixturePath(t, "stored")
	ciphertext := storedEntryCiphertext(t, path, zipFixtureBigIndex)

	z, err := openZipEntryDownload(path, zipFixtureBigIndex, zipFixturePassword)
	if err != nil {
		t.Fatalf("openZipEntryDownload returned error, %v", err)
	}
	defer z.Close()
	got, err := io.ReadAll(z.body)
	if err != nil {
		t.Fatalf("reading the entry returned error, %v", err)
	}

	if bytes.Equal(got, ciphertext) {
		t.Fatal("the download served the entry's ciphertext")
	}
	if !bytes.Equal(got, zipFixtureBig()) {
		t.Fatalf("body has %d bytes, want the fixture's %d", len(got), len(zipFixtureBig()))
	}
}

// storedEntryCiphertext returns the archive's stored bytes for the entry,
// including the 12-byte ZipCrypto header, straight from the archive file.
func storedEntryCiphertext(t *testing.T, path string, index int) []byte {
	t.Helper()
	size, offset := storedEntrySizeOffset(t, path, index)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read the fixture, %v", err)
	}
	return content[offset : offset+int64(size)]
}

// A password that happens to satisfy the one-byte header check opens the entry,
// but the CRC then ends the stream: nothing damaged is ever saved silently.
func TestZipEntryZipCryptoCRCRefusesPasswordThatPassesTheHeaderCheck(t *testing.T) {
	path := zipFixturePath(t, "stored")
	password, found := wrongPasswordPassingHeaderCheck(t, path, zipFixtureBigIndex)
	if !found {
		t.Fatal("no candidate password passed the header check")
	}

	z, err := openZipEntryDownload(path, zipFixtureBigIndex, password)
	if err != nil {
		t.Fatalf("a password passing the header check was refused at open, %v", err)
	}
	defer z.Close()

	if _, err := io.ReadAll(z.body); !errors.Is(err, yeka.ErrChecksum) {
		t.Fatalf("reading the entry returned %v, want the CRC error", err)
	}
}

// wrongPasswordPassingHeaderCheck searches candidate passwords for one the
// header check accepts, i.e. the roughly one in 256 that a wrong password is.
func wrongPasswordPassingHeaderCheck(t *testing.T, path string, index int) (string, bool) {
	t.Helper()
	for i := 0; i < 4096; i++ {
		candidate := "wrong-" + strconv.Itoa(i)
		z, err := openZipEntryDownload(path, index, candidate)
		if err != nil {
			continue
		}
		z.Close()
		return candidate, true
	}
	return "", false
}

// A corrupt body byte ends the stream with the CRC error rather than a saved
// file: the header still passes, only the data disagrees.
func TestZipEntryZipCryptoCRCEndsACorruptStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.zip")
	corruptStoredEntryBody(t, zipFixturePath(t, "stored"), path, zipFixtureBigIndex)

	z, err := openZipEntryDownload(path, zipFixtureBigIndex, zipFixturePassword)
	if err != nil {
		t.Fatalf("openZipEntryDownload returned error, %v", err)
	}
	defer z.Close()

	got, err := io.ReadAll(z.body)
	if !errors.Is(err, yeka.ErrChecksum) {
		t.Fatalf("reading the corrupt entry returned %v, want the CRC error", err)
	}
	if bytes.Equal(got, zipFixtureBig()) {
		t.Fatal("the corrupt entry was read back unchanged")
	}
}

// corruptStoredEntryBody copies the archive, flipping one byte of the entry's
// data after its 12-byte ZipCrypto header.
func corruptStoredEntryBody(t *testing.T, src string, dst string, index int) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("failed to read the fixture, %v", err)
	}
	_, offset := storedEntrySizeOffset(t, src, index)
	b[offset+12+128] ^= 0xff
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatalf("failed to write the corrupt fixture, %v", err)
	}
}

// storedEntrySizeOffset returns the entry's compressed size and the offset of
// its data in the archive.
func storedEntrySizeOffset(t *testing.T, path string, index int) (uint64, int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("failed to open the fixture, %v", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatalf("failed to stat the fixture, %v", err)
	}
	r, err := yeka.NewReader(f, fi.Size())
	if err != nil {
		t.Fatalf("failed to read the fixture's central directory, %v", err)
	}
	entry := r.File[index]
	offset, err := entry.DataOffset()
	if err != nil {
		t.Fatalf("failed to read the entry's data offset, %v", err)
	}
	return entry.CompressedSize64, offset
}

// A large deflated encrypted entry is read correctly through small buffers: the
// decryptor and the decompressor both work as streams.
func TestZipEntryZipCryptoLargeDeflatedEntryReadsInChunks(t *testing.T) {
	path := zipFixturePath(t, "deflated")

	z, err := openZipEntryDownload(path, zipFixtureBigIndex, zipFixturePassword)
	if err != nil {
		t.Fatalf("openZipEntryDownload returned error, %v", err)
	}
	defer z.Close()

	var got bytes.Buffer
	buf := make([]byte, 512)
	n, err := io.CopyBuffer(&got, z.body, buf)
	if err != nil {
		t.Fatalf("copying the entry returned error, %v", err)
	}
	if n != int64(len(zipFixtureBig())) {
		t.Fatalf("copied %d bytes, want %d", n, len(zipFixtureBig()))
	}
	if !bytes.Equal(got.Bytes(), zipFixtureBig()) {
		t.Fatalf("body differs from the fixture's content")
	}
}

// Minting refuses a wrong ZipCrypto password before a key exists, for a stored
// entry too: the header check is the proof, so the body is never read.
func TestRandZipEntryFileKeyRefusesWrongZipCryptoPassword(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredFixture(t, "zipcrypto-stored.zip")

	key, err := RandZipEntryFileKey(miso.EmptyRail(), fileId, zipFixtureBigIndex, "not-the-password")
	if key != "" {
		t.Fatalf("a wrong password minted key %q, want none", key)
	}
	assertMisoErrCode(t, err, api.ZipEntryBadPassword)
}

// Minting refuses an encrypted entry with no password before a key exists.
func TestRandZipEntryFileKeyRefusesZipCryptoEntryWithoutPassword(t *testing.T) {
	preTest(t)
	miso.SetProp(config.PropStorageDir, t.TempDir())
	fileId := seedStoredFixture(t, "zipcrypto-deflated.zip")

	key, err := RandZipEntryFileKey(miso.EmptyRail(), fileId, zipFixtureBigIndex, "")
	if key != "" {
		t.Fatalf("a missing password minted key %q, want none", key)
	}
	assertMisoErrCode(t, err, api.ZipEntryPasswordRequired)
}

// An archive whose entry merely claims encryption is refused both ways: the
// flag alone demands a password, and a password never turns the archive's
// plaintext bytes into a served entry.
func TestZipEntryDownloadNeverServesAnArchiveClaimingEncryption(t *testing.T) {
	p := writeZipEntryFixture(t, []zipEntryFixture{{Name: "note.md", Body: []byte("hello hello hello")}})
	patchZipEncrypted(t, p)

	openZipEntryRefusal(t, p, 0, "", api.ZipEntryPasswordRequired)
	openZipEntryRefusal(t, p, 0, zipFixturePassword, api.ZipEntryBadPassword)
}
