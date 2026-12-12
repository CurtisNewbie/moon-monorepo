package api

import (
	"io"
	"net/url"
	"strconv"

	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/miso"
)

var (
	ErrFileNotFound      = errs.NewErrfCode(FileNotFound, "File is not found")
	ErrFileDeleted       = errs.NewErrfCode(FileDeleted, "File has been deleted")
	ErrIllegalFormat     = errs.NewErrfCode(IllegalFormat, "Illegal format")
	ErrZipEntryNotFound  = errs.NewErrfCode(ZipEntryNotFound, "No such zip entry")
	ErrZipEntryEncrypted = errs.NewErrfCode(ZipEntryEncrypted, "Zip entry is encrypted and cannot be downloaded")

	ErrZipEntryPasswordRequired = errs.NewErrfCode(ZipEntryPasswordRequired, "Zip entry password is required")
	ErrZipEntryBadPassword      = errs.NewErrfCode(ZipEntryBadPassword, "Zip entry password is incorrect")
)

// ZipPassword is a zip entry's password, masked wherever a request is formatted
// or rendered. A request printed with %+v shows *** instead of the value, and so
// does one encoded as JSON; the plaintext is read with string(zp).
type ZipPassword string

func (ZipPassword) String() string { return "***" }

func (ZipPassword) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }

func FetchFileInfo(rail miso.Rail, req FetchFileInfoReq) (FstoreFile, error) {
	var r miso.GnResp[FstoreFile]
	err := miso.NewDynClient(rail, "/file/info", "fstore").
		AddQuery("fileId", req.FileId).
		AddQuery("uploadFileId", req.UploadFileId).
		Get().
		Json(&r)
	return r.Data, err
}

func DeleteFile(rail miso.Rail, fileId string) error {
	var r miso.GnResp[any]
	err := miso.NewDynClient(rail, "/file", "fstore").
		AddQuery("fileId", fileId).
		Delete().
		Json(&r)
	return err
}

func GenTempFileKey(rail miso.Rail, fileId string, filename string) (string, error) {
	var r miso.GnResp[string]
	err := miso.NewDynClient(rail, "/file/key", "fstore").
		AddQuery("fileId", fileId).
		AddQuery("filename", url.QueryEscape(filename)).
		Get().
		Json(&r)
	if err != nil {
		return "", err
	}
	return r.Data, nil
}

// GenZipEntryFileKey generates a temporary key scoped to one entry of a stored
// zip file, identified by its central-directory index. The response error, when
// present, keeps mini-fstore's code (ZIP_ENTRY_NOT_FOUND, ZIP_ENTRY_ENCRYPTED,
// ZIP_ENTRY_PASSWORD_REQUIRED, ZIP_ENTRY_BAD_PASSWORD, ILLEGAL_FORMAT,
// FILE_NOT_FOUND).
//
// The key is always minted by the POST form, whose body carries the password
// only when there is one: the framework logs every client URL and every JSON
// body, so the urlencoded body is the one shape that keeps the password out of
// the log.
func GenZipEntryFileKey(rail miso.Rail, fileId string, index int, password ZipPassword) (string, error) {
	form := url.Values{
		"fileId":   {fileId},
		"zipIndex": {strconv.Itoa(index)},
	}
	if password != "" {
		form.Set("password", string(password))
	}

	var r miso.GnResp[string]
	err := miso.NewDynClient(rail, "/file/key", "fstore").
		PostForm(form).
		Json(&r)
	if err != nil {
		return "", err
	}
	return r.Res()
}

// BundleItem is one file that goes into a bundle archive.
type BundleItem struct {
	FileId string `json:"fileId"`
	Name   string `json:"name"`
}

type GenBundleKeyReq struct {
	Name  string       `json:"name"`
	Items []BundleItem `json:"items"`
}

// GenBundleKey generates a temporary key for downloading an ordered list of
// files as one flat zip archive.
func GenBundleKey(rail miso.Rail, name string, items []BundleItem) (string, error) {
	var r miso.GnResp[string]
	err := miso.NewDynClient(rail, "/file/bundle/key", "fstore").
		PostJson(GenBundleKeyReq{Name: name, Items: items}).
		Json(&r)
	if err != nil {
		return "", err
	}
	return r.Res()
}

func DownloadFile(rail miso.Rail, tmpToken string, writer io.Writer) error {
	_, err := miso.NewDynClient(rail, "/file/raw", "fstore").
		AddQuery("key", tmpToken).
		Get().
		WriteTo(writer)
	return err
}

func UploadFile(rail miso.Rail, filename string, dat io.Reader) (string /* uploadFileId */, error) {
	var res miso.GnResp[string]
	err := miso.NewDynClient(rail, "/file", "fstore").
		AddHeaders(map[string]string{"filename": filename}).
		Put(dat).
		Json(&res)
	if err != nil {
		return "", err
	}
	return res.Res()
}

func TriggerFileUnzip(rail miso.Rail, req UnzipFileReq) error {
	var r miso.GnResp[any]
	err := miso.NewDynClient(rail, "/file/unzip", "fstore").
		PostJson(req).
		Json(&r)
	return err
}

type DirectDownloadFileReq struct {
	FileId string
}

func DownloadFileDirect(rail miso.Rail, fileId string, writer io.Writer) error {
	_, err := miso.NewDynClient(rail, "/file/direct", "fstore").
		AddQuery("fileId", fileId).
		Get().
		WriteTo(writer)
	return err
}

// ZipTree reads a stored zip file's folder and file tree from its central
// directory. The response error, when present, keeps mini-fstore's code
// (FILE_NOT_FOUND, ILLEGAL_FORMAT).
func ZipTree(rail miso.Rail, req ZipTreeReq) (ZipTreeResp, error) {
	var r miso.GnResp[ZipTreeResp]
	err := miso.NewDynClient(rail, "/file/zip/tree", "fstore").
		PostJson(req).
		Json(&r)
	return r.Data, err
}
