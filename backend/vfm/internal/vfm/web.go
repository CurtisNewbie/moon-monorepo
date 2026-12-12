package vfm

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"

	fstore "github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/flow"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/middleware/user-vault/auth"
	"github.com/curtisnewbie/miso/miso"
	"github.com/curtisnewbie/miso/util/atom"
	"github.com/curtisnewbie/miso/util/strutil"
	vault "github.com/curtisnewbie/user-vault/api"
	"github.com/skip2/go-qrcode"
	"gorm.io/gorm"
)

const (
	ResManageFiles    = "manage-files"
	ResManageBookmark = "manage-bookmarks"
	ResVfmMaintenance = "vfm:server:maintenance"
)

var (
	ErrUnknown      = errs.NewErrf("Unknown error, please try again")
	ErrUploadFailed = errs.NewErrf("Upload failed, please try again")
	ErrFileNotFound = errs.NewErrfCode("FILE_NOT_FOUND", "File not found")
	ErrFileDeleted  = errs.NewErrfCode("FILE_DELETED", "File deleted")
)

func PrepareWebServer(rail miso.Rail) error {

	auth.ExposeResourceInfo([]auth.Resource{
		{Code: ResManageFiles, Name: "Manage files"},
		{Code: ResManageBookmark, Name: "Manage Bookmarks"},
		{Code: ResVfmMaintenance, Name: "VFM Server Maintenance"},
	})

	return nil
}

// Check duplicate file in dir.
//
//   - misoapi-http: GET /open/api/file/upload/duplication/preflight
//   - misoapi-desc: Preflight check for duplicate file uploads
//   - misoapi-resource: ref(ResManageFiles)
func ApiPreflightCheckDuplicate(rail miso.Rail, db *gorm.DB, req PreflightCheckReq, user flow.User) (bool, error) {
	return FileExists(rail, db, req, user.UserNo)
}

// Fetch parent file.
//
//   - misoapi-http: GET /open/api/file/parent
//   - misoapi-desc: User fetch parent file info
//   - misoapi-resource: ref(ResManageFiles)
func ApiGetParentFile(rail miso.Rail, db *gorm.DB, req FetchParentFileReq, user flow.User) (*ParentFileInfo, error) {
	if req.FileKey == "" {
		return nil, errs.NewErrf("fileKey is required")
	}
	pf, ok, err := FindParentFile(rail, db, req, user)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return &pf, nil
}

// Get the page number of a file in its parent directory.
//
//   - misoapi-http: POST /open/api/file/position
//   - misoapi-desc: Get page number of a file in its parent directory under given sort/filter
//   - misoapi-resource: ref(ResManageFiles)
func ApiGetFilePosition(rail miso.Rail, db *gorm.DB, req FilePositionReq, user flow.User) (FilePositionRes, error) {
	if req.FileKey == "" {
		return FilePositionRes{Page: 1}, nil
	}
	page, err := CalcFilePosition(rail, db, req, user)
	if err != nil {
		return FilePositionRes{Page: 1}, nil
	}
	return FilePositionRes{Page: page}, nil
}

// Move file to dir.
//
//   - misoapi-http: POST /open/api/file/move-to-dir
//   - misoapi-desc: User move file into directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiMoveFileToDir(rail miso.Rail, db *gorm.DB, req MoveIntoDirReq, user flow.User) error {
	return MoveFileToDir(rail, db, req, user)
}

type BatchMoveIntoDirReq struct {
	Instructions []MoveIntoDirReq `json:"instructions"`
}

// Move multiple files to dir.
//
//   - misoapi-http: POST /open/api/file/batch-move-to-dir
//   - misoapi-desc: User move files into directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiBatchMoveFileToDir(rail miso.Rail, db *gorm.DB, req BatchMoveIntoDirReq, user flow.User) error {
	for _, r := range req.Instructions {
		if err := MoveFileToDir(rail, db, r, user); err != nil {
			return err
		}
	}
	return nil
}

// Make dir.
//
//   - misoapi-http: POST /open/api/file/make-dir
//   - misoapi-desc: User make directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiMakeDir(rail miso.Rail, db *gorm.DB, req MakeDirReq, user flow.User) (string, error) {
	return MakeDir(rail, db, req, user)
}

// List dirs.
//
//   - misoapi-http: GET /open/api/file/dir/list
//   - misoapi-desc: User list directories
//   - misoapi-resource: ref(ResManageFiles)
func ApiListDir(rail miso.Rail, db *gorm.DB, user flow.User) ([]ListedDir, error) {
	return ListDirs(rail, db, user)
}

// List files.
//
//   - misoapi-http: POST /open/api/file/list
//   - misoapi-desc: User list files
//   - misoapi-resource: ref(ResManageFiles)
func ApiListFiles(rail miso.Rail, db *gorm.DB, req ListFileReq, user flow.User) (miso.PageRes[ListedFile], error) {
	return ListFiles(rail, db, req, user)
}

// Delete files.
//
//   - misoapi-http: POST /open/api/file/delete
//   - misoapi-desc: User delete file
//   - misoapi-resource: ref(ResManageFiles)
func ApiDeleteFiles(rail miso.Rail, db *gorm.DB, req DeleteFileReq, user flow.User) error {
	return DeleteFile(rail, db, req, user, nil)
}

// Truncate dir.
//
//   - misoapi-http: POST /open/api/file/dir/truncate
//   - misoapi-desc: User delete truncate directory recursively
//   - misoapi-resource: ref(ResManageFiles)
func ApiTruncateDir(rail miso.Rail, db *gorm.DB, req DeleteFileReq, user flow.User) error {
	return TruncateDir(rail, db, req, user, true)
}

type FetchDirTreeReq struct {
	FileKey string `json:"fileKey"`
}

type DirBottomUpTreeNode struct {
	FileKey string               `json:"fileKey"`
	Name    string               `json:"name"`
	Child   *DirBottomUpTreeNode `json:"child"`
}

// Fetch dir trees, bottom up.
//
//   - misoapi-http: POST /open/api/file/dir/bottom-up-tree
//   - misoapi-desc: Fetch directory tree bottom up.
//   - misoapi-resource: ref(ResManageFiles)
func ApiFetchDirBottomUpTree(inb *miso.Inbound, db *gorm.DB, req FetchDirTreeReq, user flow.User) (*DirBottomUpTreeNode, error) {
	return FetchDirTreeBottomUp(inb.Rail(), db, req, user)
}

type DirTopDownTreeNode struct {
	FileKey string                `json:"fileKey"`
	Name    string                `json:"name"`
	Child   []*DirTopDownTreeNode `json:"child"`
}

// Fetch dir trees, top down.
//
//   - misoapi-http: GET /open/api/file/dir/top-down-tree
//   - misoapi-desc: Fetch directory tree top down.
//   - misoapi-resource: ref(ResManageFiles)
func ApiFetchDirTopDownTree(inb *miso.Inbound, db *gorm.DB, user flow.User) (*DirTopDownTreeNode, error) {
	return FetchDirTreeTopDown(inb.Rail(), db, user)
}

type BatchDeleteFileReq struct {
	FileKeys []string `json:"fileKeys"`
}

// Delete multiple files.
//
//   - misoapi-http: POST /open/api/file/delete/batch
//   - misoapi-desc: User delete file in batch
//   - misoapi-resource: ref(ResManageFiles)
func ApiBatchDeleteFile(rail miso.Rail, db *gorm.DB, req BatchDeleteFileReq, user flow.User) error {
	if len(req.FileKeys) < 31 {
		for i := range req.FileKeys {
			fk := req.FileKeys[i]
			if err := DeleteFile(rail, db, DeleteFileReq{fk}, user, nil); err != nil {
				rail.Errorf("failed to delete file, fileKey: %v, %v", fk, err)
				return err
			}
		}
		return nil
	}

	// too many file keys, delete files asynchronously
	for i := range req.FileKeys {
		fk := req.FileKeys[i]
		vfmPool.Go(func() {
			rrail := rail.NewCtx().NextSpanId()
			if err := DeleteFile(rrail, db, DeleteFileReq{fk}, user, nil); err != nil {
				rrail.Errorf("failed to delete file, fileKey: %v, %v", fk, err)
			}
		})
	}
	return nil
}

// User Create file.
//
//   - misoapi-http: POST /open/api/file/create
//   - misoapi-desc: User create file
//   - misoapi-resource: ref(ResManageFiles)
func ApiCreateFile(rail miso.Rail, db *gorm.DB, req CreateFileReq, user flow.User) error {
	_, err := CreateFile(rail, db, req, user)
	return err
}

// Update file.
//
//   - misoapi-http: POST /open/api/file/info/update
//   - misoapi-desc: User update file
//   - misoapi-resource: ref(ResManageFiles)
func ApiUpdateFile(rail miso.Rail, db *gorm.DB, req UpdateFileReq, user flow.User) error {
	return UpdateFile(rail, db, req, user)
}

// Generate file token.
//
//   - misoapi-http: POST /open/api/file/token/generate
//   - misoapi-desc: User generate temporary token
//   - misoapi-resource: ref(ResManageFiles)
func ApiGenFileTkn(rail miso.Rail, db *gorm.DB, req GenerateTempTokenReq, user flow.User) (string, error) {
	return GenTempToken(rail, db, req, user)
}

// Generate a bundle key to download a directory as a zip archive.
//
//   - misoapi-http: POST /open/api/file/dir/zip
//   - misoapi-desc: User generate temporary bundle key to download a directory as a zip archive
//   - misoapi-resource: ref(ResManageFiles)
func ApiGenDirBundleKey(rail miso.Rail, db *gorm.DB, req GenerateDirZipReq, user flow.User) (string, error) {
	return GenDirBundleKey(rail, db, req, user)
}

// Unzip file in new dir.
//
//   - misoapi-http: POST /open/api/file/unpack
//   - misoapi-desc: User unpack zip
//   - misoapi-resource: ref(ResManageFiles)
func ApiUnpackZip(rail miso.Rail, db *gorm.DB, req UnpackZipReq, user flow.User) error {
	err := UnpackZip(rail, db, user, req)
	return err
}

type ZipTreePreviewReq struct {
	FileKey string `form:"fileKey" json:"fileKey" valid:"notEmpty:fileKey is required" desc:"vfm file uuid of the zip file"`
}

// Preview a zip file's internal tree.
//
//   - misoapi-http: GET /open/api/file/zip/tree
//   - misoapi-desc: User preview a zip file's folder and file tree
//   - misoapi-resource: ref(ResManageFiles)
func ApiZipTreePreview(rail miso.Rail, db *gorm.DB, req ZipTreePreviewReq, user flow.User) (fstore.ZipTreeResp, error) {
	return PreviewZipTree(rail, db, req.FileKey, user)
}

// Mint a temporary key scoped to one entry of a zip file.
//
//   - misoapi-http: POST /open/api/file/zip/entry/token
//   - misoapi-desc: User mint a temporary key that downloads one entry of a zip file, named after the entry's
//     basename. The entry is identified by its central-directory index, as returned by the zip tree.
//   - misoapi-resource: ref(ResManageFiles)
func ApiGenZipEntryToken(rail miso.Rail, db *gorm.DB, req ZipEntryTokenReq, user flow.User) (string, error) {
	return GenZipEntryTkn(rail, db, req, user)
}

// Generate file token in QRCode.
//
//   - misoapi-raw
//   - misoapi-http: GET /open/api/file/token/qrcode
//   - misoapi-desc: User generate qrcode image for temporary token
//   - misoapi-query-doc: token: Generated temporary file key
//   - misoapi-scope: PUBLIC
func ApiGenFileTknQRCode(inb *miso.Inbound) {
	w, r := inb.Unwrap()
	rail := inb.Rail()
	token := r.URL.Query().Get("token")
	if strutil.IsBlankStr(token) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	url := miso.GetPropStr(PropVfmSiteHost) + "/fstore/file/raw?key=" + url.QueryEscape(token)
	png, err := qrcode.Encode(url, qrcode.Medium, 512)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		rail.Errorf("Failed to generate qrcode image, fileKey: %v, %v", token, err)
		return
	}

	reader := bytes.NewReader(png)
	_, err = io.Copy(w, reader)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		rail.Errorf("Failed to tranfer qrcode image, fileKey: %v, %v", token, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// List virtual folder brief infos.
//
//   - misoapi-http: GET /open/api/vfolder/brief/owned
//   - misoapi-desc: User list virtual folder briefs
//   - misoapi-resource: ref(ResManageFiles)
func ApiListVFolderBrief(rail miso.Rail, db *gorm.DB, user flow.User) ([]VFolderBrief, error) {
	return ListVFolderBrief(rail, db, user)
}

// List virtual folders.
//
//   - misoapi-http: POST /open/api/vfolder/list
//   - misoapi-desc: User list virtual folders
//   - misoapi-resource: ref(ResManageFiles)
func ApiListVFolders(rail miso.Rail, db *gorm.DB, req ListVFolderReq, user flow.User) (ListVFolderRes, error) {
	return ListVFolders(rail, db, req, user)
}

// Create virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/create
//   - misoapi-desc: User create virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiCreateVFolder(rail miso.Rail, db *gorm.DB, req CreateVFolderReq, user flow.User) (string, error) {
	return CreateVFolder(rail, db, req, user)
}

// Add file to virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/file/add
//   - misoapi-desc: User add file to virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiVFolderAddFile(rail miso.Rail, db *gorm.DB, req AddFileToVfolderReq, user flow.User) error {
	return AddFileToVFolder(rail, db, req, user)
}

// Remove file from virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/file/remove
//   - misoapi-desc: User remove file from virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiVFolderRemoveFile(rail miso.Rail, db *gorm.DB, req RemoveFileFromVfolderReq, user flow.User) error {
	return RemoveFileFromVFolder(rail, db, req, user)
}

// Share virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/share
//   - misoapi-desc: Share access to virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiShareVFolder(rail miso.Rail, db *gorm.DB, req ShareVfolderReq, user flow.User) error {
	sharedTo, e := vault.FindUser(rail, vault.FindUserReq{Username: &req.Username})
	if e != nil {
		rail.Warnf("Unable to find user, sharedTo: %s, %v", req.Username, e)
		return errs.NewErrf("Failed to find user")
	}
	return ShareVFolder(rail, db, sharedTo, req.FolderNo, user)
}

// Remove access to virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/access/remove
//   - misoapi-desc: Remove granted access to virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiRemoveVFolderAccess(rail miso.Rail, db *gorm.DB, req RemoveGrantedFolderAccessReq, user flow.User) error {
	return RemoveVFolderAccess(rail, db, req, user)
}

// List accesses to virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/granted/list
//   - misoapi-desc: List granted access to virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiListVFolderAccess(rail miso.Rail, db *gorm.DB, req ListGrantedFolderAccessReq, user flow.User) (ListGrantedFolderAccessRes, error) {
	return ListGrantedFolderAccess(rail, db, req, user)
}

// Remove virtual folder.
//
//   - misoapi-http: POST /open/api/vfolder/remove
//   - misoapi-desc: Remove virtual folder
//   - misoapi-resource: ref(ResManageFiles)
func ApiRemoveVFolder(rail miso.Rail, db *gorm.DB, req RemoveVFolderReq, user flow.User) error {
	return RemoveVFolder(rail, db, user, req)
}

// List gallery brief infos.
//
//   - misoapi-http: GET /open/api/gallery/brief/owned
//   - misoapi-desc: List owned gallery brief info
//   - misoapi-resource: ref(ResManageFiles)
func ApiListGalleryBriefs(rail miso.Rail, db *gorm.DB, user flow.User) ([]VGalleryBrief, error) {
	return ListOwnedGalleryBriefs(rail, user, db)
}

// Create gallery.
//
//   - misoapi-http: POST /open/api/gallery/new
//   - misoapi-desc: Create new gallery
//   - misoapi-resource: ref(ResManageFiles)
func ApiCreateGallery(rail miso.Rail, cmd CreateGalleryCmd, db *gorm.DB, user flow.User) (*Gallery, error) {
	return CreateGallery(rail, cmd, user, db)
}

// Update gallery.
//
//   - misoapi-http: POST /open/api/gallery/update
//   - misoapi-desc: Update gallery
//   - misoapi-resource: ref(ResManageFiles)
func ApiUpdateGallery(rail miso.Rail, cmd UpdateGalleryCmd, db *gorm.DB, user flow.User) error {
	return UpdateGallery(rail, cmd, user, db)
}

// Delete gallery.
//
//   - misoapi-http: POST /open/api/gallery/delete
//   - misoapi-desc: Delete gallery
//   - misoapi-resource: ref(ResManageFiles)
func ApiDeleteGallery(rail miso.Rail, db *gorm.DB, cmd DeleteGalleryCmd, user flow.User) error {
	return DeleteGallery(rail, db, cmd, user)
}

// List galleries.
//
//   - misoapi-http: POST /open/api/gallery/list
//   - misoapi-desc: List galleries
//   - misoapi-resource: ref(ResManageFiles)
func ApiListGalleries(rail miso.Rail, db *gorm.DB, cmd ListGalleriesCmd, user flow.User) (miso.PageRes[VGallery], error) {
	return ListGalleries(rail, cmd, user, db)
}

// Grante access to gallery.
//
//   - misoapi-http: POST /open/api/gallery/access/grant
//   - misoapi-desc: Grant access to the galleries
//   - misoapi-resource: ref(ResManageFiles)
func ApiGranteGalleryAccess(rail miso.Rail, db *gorm.DB, cmd PermitGalleryAccessCmd, user flow.User) error {
	return GrantGalleryAccessToUser(rail, db, cmd, user)
}

// Remove access to gallery.
//
//   - misoapi-http: POST /open/api/gallery/access/remove
//   - misoapi-desc: Remove access to the galleries
//   - misoapi-resource: ref(ResManageFiles)
func ApiRemoveGalleryAccess(rail miso.Rail, db *gorm.DB, cmd RemoveGalleryAccessCmd, user flow.User) error {
	return RemoveGalleryAccess(rail, db, cmd, user)
}

// List accesses to gallery.
//
//   - misoapi-http: POST /open/api/gallery/access/list
//   - misoapi-desc: List granted access to the galleries
//   - misoapi-resource: ref(ResManageFiles)
func ApiListGalleryAccess(rail miso.Rail, db *gorm.DB, cmd ListGrantedGalleryAccessCmd, user flow.User) (miso.PageRes[ListedGalleryAccessRes], error) {
	return ListedGrantedGalleryAccess(rail, db, cmd, user)
}

// List images in gallery.
//
//   - misoapi-http: POST /open/api/gallery/images
//   - misoapi-desc: List images of gallery
//   - misoapi-resource: ref(ResManageFiles)
func ApiListGalleryImages(rail miso.Rail, db *gorm.DB, cmd ListGalleryImagesCmd, user flow.User) (*ListGalleryImagesResp, error) {
	return ListGalleryImages(rail, db, cmd, user)
}

// Add image to gallery.
//
//   - misoapi-http: POST /open/api/gallery/image/transfer
//   - misoapi-desc: Host selected images on gallery
//   - misoapi-resource: ref(ResManageFiles)
func ApiTransferGalleryImage(rail miso.Rail, db *gorm.DB, cmd TransferGalleryImageReq, user flow.User) error {
	return BatchTransferAsync(rail, cmd, user, db)
}

// List versioned files.
//
//   - misoapi-http: POST /open/api/versioned-file/list
//   - misoapi-desc: List versioned files
//   - misoapi-resource: ref(ResManageFiles)
func ApiListVersionedFile(rail miso.Rail, db *gorm.DB, req ApiListVerFileReq, user flow.User) (miso.PageRes[ApiListVerFileRes], error) {
	return ListVerFile(rail, db, req, user)
}

type ApiListVerFileHistoryReq struct {
	Paging    miso.Paging `desc:"paging params" json:"paging"`
	VerFileId string      `desc:"versioned file id" valid:"notEmpty" json:"verFileId"`
}

type ApiListVerFileHistoryRes struct {
	Name        string    `desc:"file name" json:"name"`
	FileKey     string    `desc:"file key" json:"fileKey"`
	SizeInBytes int64     `desc:"size in bytes" json:"sizeInBytes"`
	UploadTime  atom.Time `desc:"last upload time" json:"uploadTime"`
	Thumbnail   string    `desc:"thumbnail token" json:"thumbnail"`
}

// List history of versioned file.
//
//   - misoapi-http: POST /open/api/versioned-file/history
//   - misoapi-desc: List versioned file history
//   - misoapi-resource: ref(ResManageFiles)
func ApiListVersionedFileHistory(rail miso.Rail, db *gorm.DB, req ApiListVerFileHistoryReq, user flow.User) (miso.PageRes[ApiListVerFileHistoryRes], error) {
	return ListVerFileHistory(rail, db, req, user)
}

type ApiQryVerFileAccuSizeReq struct {
	VerFileId string `desc:"versioned file id" valid:"notEmpty" json:"verFileId"`
}

type ApiQryVerFileAccuSizeRes struct {
	SizeInBytes int64 `desc:"total size in bytes" json:"sizeInBytes"`
}

// Fetch versioned file accumulated size.
//
//   - misoapi-http: POST /open/api/versioned-file/accumulated-size
//   - misoapi-desc: Query versioned file log accumulated size
//   - misoapi-resource: ref(ResManageFiles)
func ApiQryVersionedFileAccuSize(rail miso.Rail, db *gorm.DB, req ApiQryVerFileAccuSizeReq, user flow.User) (ApiQryVerFileAccuSizeRes, error) {
	return CalcVerFileAccuSize(rail, db, req, user)
}

// Create versioned file.
//
//   - misoapi-http: POST /open/api/versioned-file/create
//   - misoapi-desc: Create versioned file
//   - misoapi-resource: ref(ResManageFiles)
func ApiCreateVersionedFile(rail miso.Rail, db *gorm.DB, req ApiCreateVerFileReq, user flow.User) (ApiCreateVerFileRes, error) {
	return CreateVerFile(rail, db, req, user)
}

// Update versioned file.
//
//   - misoapi-http: POST /open/api/versioned-file/update
//   - misoapi-desc: Update versioned file
//   - misoapi-resource: ref(ResManageFiles)
func ApiUpdateVersionedFile(rail miso.Rail, db *gorm.DB, req ApiUpdateVerFileReq, user flow.User) error {
	return UpdateVerFile(rail, db, req, user)
}

// Delete versioned file.
//
//   - misoapi-http: POST /open/api/versioned-file/delete
//   - misoapi-desc: Delete versioned file
//   - misoapi-resource: ref(ResManageFiles)
func ApiDelVersionedFile(rail miso.Rail, db *gorm.DB, req ApiDelVerFileReq, user flow.User) error {
	return DelVerFile(rail, db, req, user)
}

// Compensate thumbnail generation
//
//   - misoapi-http: POST /compensate/thumbnail
//   - misoapi-desc: Compensate thumbnail generation
//   - misoapi-resource: ref(ResVfmMaintenance)
func ApiCompensateThumbnail(rail miso.Rail, db *gorm.DB) error {
	return CompensateThumbnail(rail, db)
}

// Regenerate video thumbnails
//
//   - misoapi-http: POST /compensate/regenerate-video-thumbnails
//   - misoapi-desc: Regenerate video thumbnails
//   - misoapi-resource: ref(ResVfmMaintenance)
func ApiRegenerateVideoThumbnail(rail miso.Rail, db *gorm.DB) error {
	return RegenerateVideoThumbnails(rail, db)
}

type ListBookmarksReq struct {
	Name *string `json:"name"`

	Paging      miso.Paging `json:"paging"`
	Blacklisted bool        `gorm:"-" json:"-"`
}

// Upload bookmark file endpoint.
//
//   - misoapi-http: PUT /bookmark/file/upload
//   - misoapi-desc: Upload bookmark file
//   - misoapi-resource: ref(ResManageBookmark)
func ApiUploadBookmarkFile(inb *miso.Inbound, user flow.User) error {
	rail := inb.Rail()
	_, r := inb.Unwrap()
	path, err := TransferTmpFile(rail, r.Body)
	if err != nil {
		return err
	}
	defer os.Remove(path)

	lock := redis.NewRLock(rail, "docindexer:bookmark:"+user.UserNo)
	if err := lock.Lock(); err != nil {
		rail.Errorf("failed to lock for bookmark upload, user: %v, %v", user.Username, err)
		return errs.NewErrf("Please try again later")
	}
	defer lock.Unlock()

	if err := ProcessUploadedBookmarkFile(rail, path, user); err != nil {
		rail.Errorf("ProcessUploadedBookmarkFile failed, user: %v, path: %v, %v", user.Username, path, err)
		return errs.NewErrf("Failed to parse bookmark file")
	}

	return nil
}

// List bookmarks endpoint.
//
//   - misoapi-http: POST /bookmark/list
//   - misoapi-desc: List bookmarks
//   - misoapi-resource: ref(ResManageBookmark)
func ApiListBookmarks(rail miso.Rail, db *gorm.DB, req ListBookmarksReq, user flow.User) (miso.PageRes[ListedBookmark], error) {
	return ListBookmarks(rail, db, req, user.UserNo)
}

type RemoveBookmarkReq struct {
	Id int64 `json:"id"`
}

// Remove bookmark endpoint.
//
//   - misoapi-http: POST /bookmark/remove
//   - misoapi-desc: Remove bookmark
//   - misoapi-resource: ref(ResManageBookmark)
func ApiRemoveBookmark(rail miso.Rail, db *gorm.DB, req RemoveBookmarkReq, user flow.User) error {
	return RemoveBookmark(rail, db, req.Id, user.UserNo)
}

// List bookmark blacklists.
//
//   - misoapi-http: POST /bookmark/blacklist/list
//   - misoapi-desc: List bookmark blacklist
//   - misoapi-resource: ref(ResManageBookmark)
func ApiListBlacklistedBookmarks(rail miso.Rail, db *gorm.DB, req ListBookmarksReq, user flow.User) (miso.PageRes[ListedBookmark], error) {
	req.Blacklisted = true
	return ListBookmarks(rail, db, req, user.UserNo)
}

// Remove bookmark blacklist.
//
//   - misoapi-http: POST /bookmark/blacklist/remove
//   - misoapi-desc: Remove bookmark blacklist
//   - misoapi-resource: ref(ResManageBookmark)
func ApiRemoveBookmarkBlacklist(rail miso.Rail, db *gorm.DB, req RemoveBookmarkReq, user flow.User) error {
	return RemoveBookmarkBlacklist(rail, db, req.Id, user.UserNo)
}

// List user browse history.
//
//   - misoapi-http: GET /history/list-browse-history
//   - misoapi-desc: List user browse history
//   - misoapi-resource: ref(ResManageFiles)
func ApiListBrowseHistory(rail miso.Rail, db *gorm.DB, user flow.User) ([]ListBrowseRecordRes, error) {
	return ListBrowseHistory(rail, db, user)
}

// Record user browse history, only files that are directly owned by the user is recorded.
//
//   - misoapi-http: POST /history/record-browse-history
//   - misoapi-desc: Record user browse history, only files that are directly owned by the user is recorded
//   - misoapi-resource: ref(ResManageFiles)
func ApiRecordBrowseHistory(rail miso.Rail, db *gorm.DB, user flow.User, req RecordBrowseHistoryReq) error {
	return RecordBrowseHistory(rail, db, user, req)
}

// Check server maintenance status.
//
//   - misoapi-http: GET /maintenance/status
//   - misoapi-desc: Check server maintenance status
//   - misoapi-resource: ref(ResVfmMaintenance)
func ApiFetchMaintenanceStatus() (MaintenanceStatus, error) {
	return CheckMaintenanceStatus()
}

// Fetch Directory Thumbnail
//
//   - misoapi-http: POST /open/api/file/dir-thumbnail
//   - misoapi-resource: ref(ResManageFiles)
func ApiFetchDirThumbnail(rail miso.Rail, db *gorm.DB, req FetchDirThumbnailReq, user flow.User) (FetchDirThumbnailRes, error) {
	return FetchDirThumbnail(rail, db, req, user)
}

// Batch Fetch Directory Thumbnail
//
//   - misoapi-http: POST /open/api/file/dir-thumbnail/batch
//   - misoapi-resource: ref(ResManageFiles)
func ApiBatchFetchDirThumbnail(rail miso.Rail, db *gorm.DB, req BatchFetchDirThumbnailReq, user flow.User) ([]DirThumbnailWithKey, error) {
	return BatchFetchDirThumbnail(rail, db, req, user)
}

// Record directory last viewed page.
//
//   - misoapi-http: POST /history/dir/last-page
//   - misoapi-desc: Record the last viewed page number for a directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiRecordDirLastPage(rail miso.Rail, db *gorm.DB, user flow.User, req RecordDirLastPageReq) error {
	return RecordDirLastPage(rail, db, user, req)
}

// Get directory last viewed page.
//
//   - misoapi-http: GET /history/dir/last-page
//   - misoapi-desc: Get the last viewed page number for a directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiGetDirLastPage(rail miso.Rail, db *gorm.DB, user flow.User, req GetDirLastPageReq) (DirLastPageRes, error) {
	return GetDirLastPage(rail, db, user, req)
}

// List directory browse history.
//
//   - misoapi-http: GET /history/list-dir-browse
//   - misoapi-desc: List directory browse history with last viewed page numbers
//   - misoapi-resource: ref(ResManageFiles)
func ApiListDirBrowseHistory(rail miso.Rail, db *gorm.DB, user flow.User) ([]DirBrowseRecord, error) {
	return ListDirBrowseHistory(rail, db, user)
}

// Reorder file (drag-and-drop ordering).
//
//   - misoapi-http: POST /open/api/file/reorder
//   - misoapi-desc: Reorder file in directory using drag-and-drop (fractional-indexing)
//   - misoapi-resource: ref(ResManageFiles)
func ApiReorderFile(rail miso.Rail, db *gorm.DB, req ReorderFileReq, user flow.User) error {
	return ReorderFile(rail, db, req, user)
}

// Get cached order-by preference.
//
//   - misoapi-http: GET /open/api/file/order-by-preference
//   - misoapi-desc: Get cached order-by preference for current user and directory
//   - misoapi-resource: ref(ResManageFiles)
func ApiGetOrderByPreference(rail miso.Rail, user flow.User, req GetOrderByPreferenceReq) (OrderByPreferenceRes, error) {
	orderBy, err := GetOrderByPreference(rail, user.UserNo, req.DirKey)
	if err != nil {
		return OrderByPreferenceRes{}, err
	}
	if orderBy == "" {
		orderBy = SortByTime
	}
	orderDir, err := GetOrderDirPreference(rail, user.UserNo, req.DirKey)
	if err != nil {
		return OrderByPreferenceRes{}, err
	}
	if orderDir == "" {
		if orderBy == SortByName {
			orderDir = "asc"
		} else {
			orderDir = "desc"
		}
	}
	return OrderByPreferenceRes{OrderBy: orderBy, OrderDir: orderDir}, nil
}

// Save order-by preference.
//
//   - misoapi-http: POST /open/api/file/order-by-preference
//   - misoapi-desc: Save order-by preference for current user and directory (cached 30 days)
//   - misoapi-resource: ref(ResManageFiles)
func ApiSaveOrderByPreference(rail miso.Rail, req OrderByPreferenceReq, user flow.User) error {
	if req.OrderBy == "" {
		return nil
	}
	if err := SaveOrderByPreference(rail, user.UserNo, req.DirKey, req.OrderBy); err != nil {
		return err
	}
	if req.OrderDir != "" {
		if err := SaveOrderDirPreference(rail, user.UserNo, req.DirKey, req.OrderDir); err != nil {
			return err
		}
	}
	return nil
}
