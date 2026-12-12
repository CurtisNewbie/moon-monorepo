package fstore

import (
	"compress/flate"
	"errors"
	"hash/crc32"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/miso"
	"github.com/yeka/zip"
)

// zipAESMethod is the WinZip AES compression method. yeka/zip reads it from the
// entry's AES extra and replaces it with the original method, so it survives as
// the entry's method only when the reader could not parse that extra.
const zipAESMethod = 99

// errZipEntryCannotBeOpened is the refusal for an entry whose data cannot be
// opened under its compression method. Callers add the internal detail.
func errZipEntryCannotBeOpened() *errs.MisoErr {
	return errs.NewErrfCode(api.IllegalFormat, "Zip entry cannot be opened")
}

// zipArchive is one opened archive: the central directory read by yeka/zip and
// the file it was read from, which also addresses entry data directly.
type zipArchive struct {
	file    *os.File
	entries *zip.Reader
}

func (a *zipArchive) Close() error {
	return a.file.Close()
}

// zipEntryDownload is one opened central-directory entry of a stored archive.
type zipEntryDownload struct { // Name is the basename the browser should save the entry as.
	Name string

	// Encrypted is true when the stored entry is password-protected.
	Encrypted bool

	body       io.Reader
	entryClose io.Closer
	zipClose   io.Closer
}

func (z *zipEntryDownload) Close() error {
	if z.entryClose != nil {
		z.entryClose.Close()
	}
	if z.zipClose != nil {
		return z.zipClose.Close()
	}
	return nil
}

// openZipEntryDownload reads the archive's central directory and opens the
// entry at index. An index that names no entry, a folder entry, or an entry
// without a path segment is refused with ZIP_ENTRY_NOT_FOUND. An entry whose
// AES extra the reader cannot parse is refused with ZIP_ENTRY_ENCRYPTED. An
// encrypted entry is refused with ZIP_ENTRY_PASSWORD_REQUIRED without a
// password, and with ZIP_ENTRY_BAD_PASSWORD when the password does not open it.
// A plain entry ignores the password. An archive that cannot be read, or an
// entry that cannot be opened under its compression method, is refused with
// ILLEGAL_FORMAT.
//
// The password is proven while opening — by the ZipCrypto header's check byte or
// by AES's key verification — before any body byte and before any key exists.
// Nothing of the entry is read beyond that, so the returned body streams.
func openZipEntryDownload(path string, index int, password string) (*zipEntryDownload, error) {
	archive, err := openZipArchive(path)
	if err != nil {
		return nil, err
	}

	entry, err := zipEntryAt(archive.entries, index)
	if err != nil {
		archive.Close()
		return nil, err
	}

	if entry.Method == zipAESMethod {
		archive.Close()
		return nil, api.ErrZipEntryEncrypted.New()
	}

	name := zipEntryBaseName(entry.Name)
	if name == "" {
		// an entry made only of separators has no node in the preview and no
		// downloadable name
		archive.Close()
		return nil, api.ErrZipEntryNotFound.New()
	}

	body, entryClose, err := openZipEntryBody(archive, entry, password)
	if err != nil {
		archive.Close()
		return nil, err
	}
	return &zipEntryDownload{
		Name:       name,
		Encrypted:  entry.IsEncrypted(),
		body:       body,
		entryClose: entryClose,
		zipClose:   archive,
	}, nil
}

// openZipEntryBody opens the entry's decompressed bytes, refusing a password
// that does not open it. It returns the reader to stream, and the closer that
// releases what the reader holds.
func openZipEntryBody(archive *zipArchive, entry *zip.File, password string) (io.Reader, io.Closer, error) {
	encryption := zipEntryEncryptionOf(entry)
	if encryption != zipEntryPlain && password == "" {
		return nil, nil, api.ErrZipEntryPasswordRequired.New()
	}

	switch encryption {
	case zipEntryAES:
		// yeka/zip decrypts AES entries as a stream and verifies the password
		// verifier while opening
		entry.SetPassword(password)
		body, err := entry.Open()
		if err != nil {
			if errors.Is(err, zip.ErrPassword) {
				return nil, nil, api.ErrZipEntryBadPassword.
					WithInternalMsg("failed to open encrypted zip entry, name: %v, %v", entry.Name, err)
			}
			return nil, nil, errZipEntryCannotBeOpened().
				WithInternalMsg("failed to open zip entry, name: %v, %v", entry.Name, err)
		}
		return body, body, nil

	case zipEntryZipCrypto:
		// yeka/zip's ZipCrypto path reads the whole entry into memory and never
		// checks the header, so this path is ours and streams
		return openZipCryptoEntryBody(archive, entry, password)
	}

	// a plain entry ignores the password
	body, err := entry.Open()
	if err != nil {
		return nil, nil, errZipEntryCannotBeOpened().
			WithInternalMsg("failed to open zip entry, name: %v, %v", entry.Name, err)
	}
	return body, body, nil
}

// openZipCryptoEntryBody decrypts, decompresses and CRC-checks a ZipCrypto entry
// as it is read. The entry's ciphertext is addressed from the archive file: the
// 12-byte header carries the password check, and the rest decrypts through the
// entry's decompressor without ever holding the entry.
func openZipCryptoEntryBody(archive *zipArchive, entry *zip.File, password string) (io.Reader, io.Closer, error) {
	offset, err := entry.DataOffset()
	if err != nil {
		return nil, nil, errs.NewErrfCode(api.IllegalFormat, "Zip entry cannot be read").
			WithInternalMsg("failed to read the entry's data offset, name: %v, %v", entry.Name, err)
	}
	if entry.CompressedSize64 < zipCryptoHeaderLen {
		return nil, nil, errs.NewErrfCode(api.IllegalFormat, "Zip entry cannot be read").
			WithInternalMsg("zipcrypto entry is shorter than its header, name: %v, compressed size: %v", entry.Name, entry.CompressedSize64)
	}

	plain, err := newZipCryptoBody(
		io.NewSectionReader(archive.file, offset, int64(entry.CompressedSize64)),
		password,
		zipCryptoCheckByte(entry),
	)
	if err != nil {
		return nil, nil, err
	}

	var body io.Reader = plain
	var decompressor io.Closer
	switch entry.Method {
	case zip.Store:
	case zip.Deflate:
		fr := flate.NewReader(plain)
		body, decompressor = fr, fr
	default:
		return nil, nil, errZipEntryCannotBeOpened().
			WithInternalMsg("unsupported compression method for a zipcrypto entry, name: %v, method: %v", entry.Name, entry.Method)
	}

	return &zipCRCCheck{r: body, sum: crc32.NewIEEE(), want: entry.CRC32}, decompressor, nil
}

// openZipArchive opens the archive file and reads its central directory.
func openZipArchive(path string) (*zipArchive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip file cannot be read").
			WithInternalMsg("failed to open zip file, path: %v, %v", path, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip file cannot be read").
			WithInternalMsg("failed to stat zip file, path: %v, %v", path, err)
	}
	entries, err := zip.NewReader(f, fi.Size())
	if err != nil {
		f.Close()
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip file cannot be read").
			WithInternalMsg("failed to read zip file's central directory, path: %v, %v", path, err)
	}
	return &zipArchive{file: f, entries: entries}, nil
}

// zipEntryAt returns the entry at index. The folder check matches the tree
// builder: an entry is a folder when its file info says so, or when its name
// ends with a separator.
func zipEntryAt(r *zip.Reader, index int) (*zip.File, error) {
	if index < 0 || index >= len(r.File) {
		return nil, api.ErrZipEntryNotFound.New()
	}
	entry := r.File[index]
	if entry.FileInfo().IsDir() || strings.HasSuffix(entry.Name, "\\") {
		return nil, api.ErrZipEntryNotFound.New()
	}
	return entry, nil
}

// zipEntryBaseName returns the entry's last path segment after both separators
// are normalised, or "" when the name has no segment.
func zipEntryBaseName(name string) string {
	segments := strings.FieldsFunc(name, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	if len(segments) == 0 {
		return ""
	}
	return segments[len(segments)-1]
}

// RandZipEntryFileKey mints a key scoped to one entry of a stored zip file.
//
// The archive is re-read and the index is validated before any key exists: an
// out-of-range, folder or nameless entry is refused with ZIP_ENTRY_NOT_FOUND, an
// unreadable archive or an entry that cannot be opened with ILLEGAL_FORMAT. An
// encrypted entry is refused with ZIP_ENTRY_PASSWORD_REQUIRED when password is
// empty, and with ZIP_ENTRY_BAD_PASSWORD when password does not open it. A
// missing or deleted file is refused with FILE_NOT_FOUND. The key payload carries
// the entry's central-directory index, its basename, and the password only when
// the entry must be decrypted.
func RandZipEntryFileKey(rail miso.Rail, fileId string, index int, password api.ZipPassword) (string, error) {
	df, err := findDFile(fileId)
	if err != nil {
		return "", ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", fileId, err)
	}
	if df.IsDeleted() {
		return "", ErrFileNotFound.WithInternalMsg("file is logically deleted, fileId: %v", fileId)
	}

	entry, err := openZipEntryDownload(df.StoragePath(), index, string(password))
	if err != nil {
		return "", err
	}
	defer entry.Close()

	var keyPassword api.ZipPassword // a plain entry keeps no password
	if entry.Encrypted {
		keyPassword = password
	}
	return randFileKey(rail, entry.Name, fileId, &index, keyPassword)
}

// downloadZipEntryKey streams the entry the key is scoped to, decrypting it with
// the password the key carries.
func downloadZipEntryKey(w http.ResponseWriter, ff DFile, index int, password string) error {
	entry, err := openZipEntryDownload(ff.StoragePath(), index, password)
	if err != nil {
		return err
	}
	defer entry.Close()
	return streamZipEntryDownload(w, entry)
}

// streamZipEntryDownload writes the entry's decompressed bytes as they are
// read. No Content-Length is set, so the response is chunked, and no range is
// served. The entry basename and its extension drive the download headers.
func streamZipEntryDownload(w http.ResponseWriter, z *zipEntryDownload) error {
	headers := w.Header()
	headers.Set("Content-Type", zipEntryContentType(z.Name))
	headers.Set("Content-Disposition", zipEntryContentDisposition(z.Name))

	if _, err := io.Copy(w, z.body); err != nil {
		return errs.Wrapf(err, "failed to stream zip entry %v", z.Name)
	}
	return nil
}

// zipEntryContentDisposition builds an attachment header for name. Control
// characters become '_' and mime.FormatMediaType quotes and escapes the rest,
// so a crafted entry name cannot inject or break a header.
func zipEntryContentDisposition(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": b.String()})
	return cd
}

// zipEntryContentType returns the content type of the entry basename's
// extension.
func zipEntryContentType(name string) string {
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
