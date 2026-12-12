package fstore

import (
	"archive/zip"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/miso"
)

// zipAESMethod is the WinZip AES compression method. archive/zip refuses it at
// Open, but it is checked with the encryption flag so both answer the same way.
const zipAESMethod = 99

// zipEntryDownload is one opened central-directory entry of a stored archive.
type zipEntryDownload struct { // Name is the basename the browser should save the entry as.
	Name string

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
// entry at index, decompressing nothing yet. An index that names no entry, a
// folder entry, or an entry without a path segment is refused with
// ZIP_ENTRY_NOT_FOUND. An encrypted entry is refused with ZIP_ENTRY_ENCRYPTED.
// An archive that cannot be read, or an entry that cannot be opened under its
// compression method, is refused with ILLEGAL_FORMAT.
//
// Opening and closing is the whole validation the mint needs: archive/zip
// reports an unsupported method from Open, before any byte is read.
func openZipEntryDownload(path string, index int) (*zipEntryDownload, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip file cannot be read").
			WithInternalMsg("failed to open zip file, path: %v, %v", path, err)
	}

	entry, err := zipEntryAt(r, index)
	if err != nil {
		r.Close()
		return nil, err
	}

	// archive/zip does not decrypt; it would hand ciphertext to the inflater for
	// a deflated entry and stream the ciphertext for a stored one
	if entry.Flags&0x1 != 0 || entry.Method == zipAESMethod {
		r.Close()
		return nil, api.ErrZipEntryEncrypted.New()
	}

	name := zipEntryBaseName(entry.Name)
	if name == "" {
		// an entry made only of separators has no node in the preview and no
		// downloadable name
		r.Close()
		return nil, api.ErrZipEntryNotFound.New()
	}

	body, err := entry.Open()
	if err != nil {
		r.Close()
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip entry cannot be opened").
			WithInternalMsg("failed to open zip entry, path: %v, index: %v, name: %v, %v", path, index, entry.Name, err)
	}

	return &zipEntryDownload{
		Name:       name,
		body:       body,
		entryClose: body,
		zipClose:   r,
	}, nil
}

// zipEntryAt returns the entry at index. The folder check matches the tree
// builder: an entry is a folder when its file info says so, or when its name
// ends with a separator.
func zipEntryAt(r *zip.ReadCloser, index int) (*zip.File, error) {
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
// unreadable archive or an entry that cannot be opened with ILLEGAL_FORMAT. A
// missing or deleted file is refused with FILE_NOT_FOUND. The key payload carries
// the entry's central-directory index and its basename.
func RandZipEntryFileKey(rail miso.Rail, fileId string, index int) (string, error) {
	df, err := findDFile(fileId)
	if err != nil {
		return "", ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", fileId, err)
	}
	if df.IsDeleted() {
		return "", ErrFileNotFound.WithInternalMsg("file is logically deleted, fileId: %v", fileId)
	}

	entry, err := openZipEntryDownload(df.StoragePath(), index)
	if err != nil {
		return "", err
	}
	defer entry.Close()

	return randFileKey(rail, entry.Name, fileId, &index)
}

// downloadZipEntryKey streams the entry the key is scoped to.
func downloadZipEntryKey(w http.ResponseWriter, ff DFile, index int) error {
	entry, err := openZipEntryDownload(ff.StoragePath(), index)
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
