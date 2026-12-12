package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/mini-fstore/internal/fstore"
	"github.com/curtisnewbie/mini-fstore/internal/metrics"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/middleware/mysql"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/middleware/user-vault/auth"
	"github.com/curtisnewbie/miso/miso"
	"github.com/curtisnewbie/miso/util/randutil"
	"github.com/gin-gonic/gin"
)

const (
	headerAuthorization = "Authorization"
)

const (
	ResCodeFstoreUpload      = "fstore-upload"
	ResCodeFstoreMaintenance = "fstore:server:maintenance"
)

func PrepareWebServer(rail miso.Rail) error {
	RegisterApi()

	miso.AddInterceptor(func(c *gin.Context, next func()) {
		url := c.Request.RequestURI

		// endpoints for file backup
		if strings.HasPrefix(url, "/backup") {

			// disabled
			if !miso.GetPropBool(config.PropBackupEnabled) || miso.GetPropStr(config.PropBackupAuthSecret) == "" {
				miso.Infof("Reject request to %v, backup endpoint disabled", url)
				c.AbortWithStatus(404)
				return
			}
			// not authorized
			if err := fstore.CheckBackupAuth(rail, c.Request.Header.Get(headerAuthorization)); err != nil {
				miso.Infof("Reject request to %v, request not authorized", url)
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}

		next()
	})

	auth.ExposeResourceInfo([]auth.Resource{
		{Name: "Fstore File Upload", Code: ResCodeFstoreUpload},
		{Name: "Fstore Server Maintenance", Code: ResCodeFstoreMaintenance},
	})

	return nil
}

// Streaming file.
//
//   - misoapi-raw
//   - misoapi-http: GET /file/stream
//   - misoapi-scope: PUBLIC
//   - misoapi-query-doc: key: temporary file key
//   - misoapi-desc: Media streaming using temporary file key, the file_key's ttl is extended with each subsequent
//     request. This endpoint is expected to be accessible publicly without authorization, since a temporary
//     file_key is generated and used.
func ApiTempKeyStreamFile(inb *miso.Inbound) {
	rail := inb.Rail()
	w, r := inb.Unwrap()
	query := r.URL.Query()
	key := strings.TrimSpace(query.Get("key"))
	if key == "" {
		w.WriteHeader(404)
		return
	}

	if e := fstore.StreamFileKey(rail, w, r, key); e != nil {
		rail.Warnf("Failed to stream by fileKey, %v", e)
		w.WriteHeader(404)
		return
	}
}

// Download file.
//
//   - misoapi-raw
//   - misoapi-http: GET /file/raw
//   - misoapi-scope: PUBLIC
//   - misoapi-query-doc: key: temporary file key
//   - misoapi-desc: Download file using temporary file key. This endpoint is expected to be accessible
//     publicly without authorization, since a temporary file_key is generated and used.
func ApiTempKeyDownloadFile(inb *miso.Inbound) {
	rail := inb.Rail()
	w, r := inb.Unwrap()
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		w.WriteHeader(404)
		return
	}

	if e := fstore.DownloadFileKey(rail, w, key); e != nil {
		rail.Warnf("Failed to download by fileKey, %v", e)
		w.WriteHeader(404)
		return
	}
}

// Download a bundle of files as a flat zip archive.
//
//   - misoapi-raw
//   - misoapi-http: GET /file/bundle
//   - misoapi-scope: PUBLIC
//   - misoapi-query-doc: key: temporary bundle key
//   - misoapi-desc: Download files as a flat zip archive using a temporary bundle key. Entries are stored
//     rather than deflated. Publicly accessible without authorization, since a temporary bundle key is
//     generated and used.
func ApiTempKeyDownloadBundle(inb *miso.Inbound) {
	w, r := inb.Unwrap()
	downloadBundle(inb.Rail(), w, r)
}

// downloadBundle is the body of ApiTempKeyDownloadBundle. It writes an error
// status only while no body byte has been written; once the archive has begun
// streaming, the failure is logged and the status is left alone.
func downloadBundle(rail miso.Rail, w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	tw := &bodyTrackingWriter{ResponseWriter: w}
	if e := fstore.DownloadBundleKey(rail, tw, key); e != nil {
		rail.Warnf("Failed to download bundle by bundleKey, %v", e)
		if !tw.wroteBody {
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// bodyTrackingWriter records whether any response body byte has been written.
type bodyTrackingWriter struct {
	http.ResponseWriter
	wroteBody bool
}

func (b *bodyTrackingWriter) Write(p []byte) (int, error) {
	n, err := b.ResponseWriter.Write(p)
	if n > 0 {
		b.wroteBody = true
	}
	return n, err
}

func (b *bodyTrackingWriter) Flush() {
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Upload file.
//
//   - misoapi-http: PUT /file
//   - misoapi-resource: ref(ResCodeFstoreUpload)
//   - misoapi-header: filename: name of the uploaded file
//   - misoapi-desc: Upload file. A temporary file_id is returned, which should be used to exchange
//     the real file_id
func ApiUploadFile(inb *miso.Inbound) (string, error) {
	rail := inb.Rail()
	_, r := inb.Unwrap()
	fname := strings.TrimSpace(r.Header.Get("filename"))
	if fname == "" {
		return "", fstore.ErrFilenameRequired
	}
	if n, err := url.QueryUnescape(fname); err == nil {
		fname = n
	}

	fileId, e := fstore.UploadFile(rail, r.Body, fname)
	if e != nil {
		return "", e
	}

	// generate a random file key for the backend server to retrieve the
	// actual fileId later (this is to prevent user guessing others files' fileId,
	// the fileId should be used internally within the system)
	tempFileId := randutil.ERand(40)

	cmd := redis.GetRedis().Set(rail.Context(), "mini-fstore:upload:fileId:"+tempFileId, fileId, 6*time.Hour)
	if cmd.Err() != nil {
		return "", fmt.Errorf("failed to cache the generated fake fileId, %v", e)
	}
	rail.Infof("Generated fake fileId '%v' for '%v'", tempFileId, fileId)

	return tempFileId, nil
}

type FileInfoReq struct {
	FileId       string `form:"fileId" desc:"actual file_id of the file record"`
	UploadFileId string `form:"uploadFileId" desc:"temporary file_id returned when uploading files"`
}

// Fetch file info.
//
//   - misoapi-http: GET /file/info
//   - misoapi-desc: Fetch file info
func ApiGetFileInfo(inb *miso.Inbound, req FileInfoReq) (api.FstoreFile, error) {
	// fake fileId for uploaded file
	if req.UploadFileId != "" {
		rcmd := redis.GetRedis().Get(inb.Context(), "mini-fstore:upload:fileId:"+req.UploadFileId)
		if rcmd.Err() != nil {
			if redis.IsNil(rcmd.Err()) {
				// invalid fileId, or the uploadFileId has expired
				return api.FstoreFile{}, fstore.ErrFileNotFound
			}
			return api.FstoreFile{}, rcmd.Err()
		}
		req.FileId = rcmd.Val() // the cached fileId, the real one
	}

	// using real fileId
	if req.FileId == "" {
		return api.FstoreFile{}, fstore.ErrFileNotFound
	}

	f, ef := fstore.FindFile(inb.Rail(), mysql.GetMySQL(), req.FileId)
	if ef != nil {
		return api.FstoreFile{}, ef
	}
	if f.IsZero() {
		return api.FstoreFile{}, fstore.ErrFileNotFound
	}
	return api.FstoreFile{
		FileId:     f.FileId,
		Name:       f.Name,
		Status:     f.Status,
		Size:       f.Size,
		Md5:        f.Md5,
		UplTime:    f.UplTime,
		LogDelTime: f.LogDelTime,
		PhyDelTime: f.PhyDelTime,
	}, nil
}

type DownloadFileReq struct {
	FileId   string `form:"fileId" desc:"actual file_id of the file record"`
	Filename string `form:"filename" desc:"the name that will be used when downloading the file"`
	ZipIndex *int   `form:"zipIndex" desc:"zero-based central-directory index of the zip entry to download, absent to download the whole file"`
}

// DownloadZipEntryKeyReq is the POST form body of /file/key. The password
// travels here rather than in a query so it reaches no URL and no request log:
// the framework logs every client URL and every JSON body, and masks this field
// when a request is formatted.
type DownloadZipEntryKeyReq struct {
	FileId   string          `form:"fileId" desc:"actual file_id of the file record"`
	ZipIndex *int            `form:"zipIndex" desc:"zero-based central-directory index of the zip entry to download"`
	Password api.ZipPassword `form:"password" desc:"the archive's password, required when the entry is encrypted"`
}

// Generate random file key for downloading or streaming the file.
//
//   - misoapi-http: GET /file/key
//   - misoapi-desc: Generate temporary file key for downloading and streaming. This endpoint is expected
//     to be called internally by another backend service that validates the ownership of the file properly.
//     With zipIndex, the key is scoped to that one entry of the stored zip file and the whole archive is
//     re-read to validate it before any key exists; the key's download name is the entry's basename. A
//     password never travels in this endpoint's URL.
func ApiGenFileKey(inb *miso.Inbound, req DownloadFileReq) (string, error) {
	return genFileKey(inb.Rail(), req.FileId, req.Filename, req.ZipIndex, "")
}

// Generate a temporary file key for one zip entry, with the archive's password
// in the form body.
//
//   - misoapi-http: POST /file/key
//   - misoapi-desc: Generate temporary file key for one entry of a stored zip file. The archive's password
//     travels in the form body, never in the URL, because /file/key's URL is logged while a form body is not.
//     zipIndex is required: this endpoint mints entry keys only. The key expires in thirty minutes.
func ApiGenZipEntryFileKey(inb *miso.Inbound, req DownloadZipEntryKeyReq) (string, error) {
	if req.ZipIndex == nil {
		return "", errs.ErrIllegalArgument.WithInternalMsg("POST /file/key requires zipIndex, fileId: %v", req.FileId)
	}
	return genFileKey(inb.Rail(), req.FileId, "", req.ZipIndex, req.Password)
}

// genFileKey mints a whole-file key or, with zipIndex, a key scoped to that one
// entry. password is empty for a key that must not decrypt. It is never logged:
// every line here names the file key, fileId and index only.
func genFileKey(rail miso.Rail, fileId string, filename string, zipIndex *int, password api.ZipPassword) (string, error) {
	timer := metrics.GenFileKeyTimer()
	defer timer.ObserveDuration()

	fileId = strings.TrimSpace(fileId)
	if fileId == "" {
		return "", fstore.ErrFileNotFound.New()
	}

	if zipIndex != nil {
		k, re := fstore.RandZipEntryFileKey(rail, fileId, *zipIndex, password)
		if re != nil {
			rail.Warnf("Failed to generate zip entry key, fileId: %v, zipIndex: %v, %v", fileId, *zipIndex, re)
			return "", re
		}
		rail.Infof("Generated random key %s for fileId %s, zipIndex: %v", k, fileId, *zipIndex)
		return k, nil
	}

	unescaped, err := url.QueryUnescape(filename)
	if err == nil {
		filename = unescaped
	}
	filename = strings.TrimSpace(filename)

	k, re := fstore.RandFileKey(rail, filename, fileId)
	rail.Infof("Generated random key %s for fileId %s (using filename: '%s')", k, fileId, filename)
	return k, re
}

// Generate random bundle key for downloading several files as one zip archive.
//
//   - misoapi-http: POST /file/bundle/key
//   - misoapi-desc: Generate a temporary bundle key for downloading an ordered list of files as a flat zip
//     archive. This endpoint is expected to be called internally by another backend service that validates
//     the ownership of the files properly.
func ApiGenBundleKey(inb *miso.Inbound, req api.GenBundleKeyReq) (string, error) {
	rail := inb.Rail()
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return "", fstore.ErrFilenameRequired
	}

	k, re := fstore.RandBundleKey(rail, name, req.Items)
	if re != nil {
		return "", re
	}
	rail.Infof("Generated bundle key %s for %d entries (using archive name: '%s')", k, len(req.Items), name)
	return k, nil
}

// Download file directly without temporary key.
//
//   - misoapi-raw
//   - misoapi-http: GET /file/direct
//   - misoapi-query: fileId: actual file_id of the file record
//   - misoapi-desc: Download files directly using file_id. This endpoint is expected to be protected and only used
//     internally by another backend service. Users can eaily steal others file_id and attempt to download the file,
//     so it's better not be exposed to the end users.
func ApiDirectDownloadFile(inb *miso.Inbound) {
	rail := inb.Rail()
	w, r := inb.Unwrap()
	fileId := r.URL.Query().Get("fileId")
	if fileId == "" {
		rail.Warnf("missing fileId")
		w.WriteHeader(http.StatusNotFound)
		return
	}

	if e := fstore.DownloadFile(rail, w, fileId); e != nil {
		rail.Warnf("Failed to DownloadFile using fileId: %v, %v", fileId, e)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
}

type DeleteFileReq struct {
	FileId string `form:"fileId" valid:"notEmpty" desc:"actual file_id of the file record"`
}

// Mark file deleted.
//
//   - misoapi-http: DELETE /file
//   - misoapi-desc: Mark file as deleted.
func ApiDeleteFile(inb *miso.Inbound, req DeleteFileReq) (any, error) {
	rail := inb.Rail()
	fileId := strings.TrimSpace(req.FileId)
	if fileId == "" {
		return nil, fstore.ErrFileNotFound
	}
	return nil, fstore.LDelFile(rail, mysql.GetMySQL(), fileId)
}

// Unzip files.
//
//   - misoapi-http: POST /file/unzip
//   - misoapi-desc: Unzip archive, upload all the zip entries, and reply the final results back to the caller
//     asynchronously
func ApiUnzipFile(inb *miso.Inbound, req api.UnzipFileReq) (any, error) {
	rail := inb.Rail()
	return nil, fstore.TriggerUnzipFilePipeline(rail, mysql.GetMySQL(), req)
}

// Read a zip file's internal tree.
//
//   - misoapi-http: POST /file/zip/tree
//   - misoapi-desc: Read a stored zip file's folder and file tree from its central directory. No entry is decompressed
//     and nothing is written. The depth and entry caps fall back to the server defaults when zero.
func ApiZipTree(inb *miso.Inbound, req api.ZipTreeReq) (api.ZipTreeResp, error) {
	return fstore.ZipTree(inb.Rail(), mysql.GetMySQL(), req.FileId, req.MaxDepth, req.MaxEntries)
}

// List files (for backup).
//
//   - misoapi-http: POST /backup/file/list
//   - misoapi-desc: Backup tool list files
//   - misoapi-scope: PUBLIC
//   - misoapi-header: Authorization: Basic Authorization
func ApiBackupListFiles(inb *miso.Inbound, req fstore.ListBackupFileReq) (fstore.ListBackupFileResp, error) {
	rail := inb.Rail()
	rail.Infof("Backup tool listing files %+v", req)
	return fstore.ListBackupFiles(rail, mysql.GetMySQL(), req)
}

// Download file (for backup).
//
//   - misoapi-raw
//   - misoapi-http: GET /backup/file/raw
//   - misoapi-desc: Backup tool download file
//   - misoapi-scope: PUBLIC
//   - misoapi-header: Authorization: Basic Authorization
//   - misoapi-query: fileId: actual file_id of the file record
func ApiBackupDownFile(inb *miso.Inbound) {
	rail := inb.Rail()
	w, r := inb.Unwrap()
	fileId := strings.TrimSpace(r.URL.Query().Get("fileId"))
	rail.Infof("Backup tool download file, fileId: %v", fileId)

	if e := fstore.DownloadFile(rail, w, fileId); e != nil {
		rail.Errorf("Download file failed, %v", e)
		if errors.Is(e, fstore.ErrFileNotFound) {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		w.WriteHeader(http.StatusForbidden)
		return
	}
}

// Delete file that were marked deleted (for maintenance).
//
//   - misoapi-http: POST /maintenance/remove-deleted
//   - misoapi-desc: Remove files that are logically deleted and not linked (symbolically)
//   - misoapi-resource: ref(ResCodeFstoreMaintenance)
func ApiRemoveDeletedFiles(inb *miso.Inbound) (any, error) {
	rail := inb.Rail()
	return nil, fstore.RemoveDeletedFiles(rail, mysql.GetMySQL())
}

// Sanitize storage, cleanup dangling files (for maintenance).
//
//   - misoapi-http: POST /maintenance/sanitize-storage
//   - misoapi-desc: Sanitize storage, remove files in storage directory that don't exist in database
//   - misoapi-resource: ref(ResCodeFstoreMaintenance)
func ApiSanitizeStorage(inb *miso.Inbound) (any, error) {
	rail := inb.Rail()
	return nil, fstore.SanitizeStorage(rail)
}

// Compute file checksum (for maintenance).
//
//   - misoapi-http: POST /maintenance/compute-checksum
//   - misoapi-desc: Compute files' checksum if absent
func ApiComputeChecksum(inb *miso.Inbound) (any, error) {
	rail := inb.Rail()
	return nil, fstore.ComputeFilesChecksum(rail, mysql.GetMySQL())
}

// Fetch storage info.
//
//   - misoapi-http: Get /storage/info
//   - misoapi-desc: Fetch storage info
//   - misoapi-resource: ref(ResCodeFstoreMaintenance)
func ApiFetchStorageInfo(inb *miso.Inbound) (fstore.StorageInfo, error) {
	return fstore.LoadStorageInfo(), nil
}

// Fetch storage usage info.
//
//   - misoapi-http: Get /storage/usage-info
//   - misoapi-desc: Fetch storage usage info
//   - misoapi-resource: ref(ResCodeFstoreMaintenance)
func ApiFetchStorageUsageInfo(inb *miso.Inbound) ([]fstore.StorageUsageInfo, error) {
	return fstore.LoadStorageUsageInfoCached(inb.Rail())
}

// Check server maintenance status.
//
//   - misoapi-http: GET /maintenance/status
//   - misoapi-desc: Check server maintenance status
//   - misoapi-resource: ref(ResCodeFstoreMaintenance)
func ApiFetchMaintenanceStatus() (fstore.MaintenanceStatus, error) {
	return fstore.CheckMaintenanceStatus()
}
