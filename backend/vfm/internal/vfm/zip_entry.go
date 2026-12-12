package vfm

import (
	fstore "github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/flow"
	"github.com/curtisnewbie/miso/miso"
	"gorm.io/gorm"
)

type ZipEntryTokenReq struct {
	// vfm file uuid of the zip file.
	FileKey string `json:"fileKey" valid:"notEmpty:fileKey is required" desc:"vfm file uuid of the zip file"`

	// The entry's zero-based position in the archive's central directory, as
	// returned by the zip tree.
	Index *int `json:"index" valid:"notNil:index is required" desc:"zero-based central-directory index of the entry"`

	// The archive's password, required only when the entry is encrypted. It is
	// forwarded to mini-fstore and never echoed, logged or stored. ZipPassword
	// prints *** wherever this request is formatted.
	Password fstore.ZipPassword `json:"password" desc:"the archive's password, required when the entry is encrypted"`
}

// zipEntryTokenDeps is the handler seam: the mini-fstore mint is replaced with a
// fake in tests.
type zipEntryTokenDeps struct {
	mintKey func(rail miso.Rail, fileId string, index int, password fstore.ZipPassword) (string, error)
}

func defaultZipEntryTokenDeps() zipEntryTokenDeps {
	return zipEntryTokenDeps{mintKey: fstore.GenZipEntryFileKey}
}

// newZipEntryTokenDeps is replaced by tests to fake the mini-fstore client at
// the handler seam.
var newZipEntryTokenDeps = defaultZipEntryTokenDeps

func GenZipEntryTkn(rail miso.Rail, db *gorm.DB, req ZipEntryTokenReq, user flow.User) (string, error) {
	// entry download follows the whole-file download rule: the uploader, or a
	// user granted the containing vfolder. The preview stays uploader-only.
	if req.Index == nil {
		return "", errs.ErrIllegalArgument.New()
	}
	f, err := validateFileAccess(rail, db, req.FileKey, user.UserNo)
	if err != nil {
		return "", err
	}
	if !f.IsFile() {
		return "", errs.ErrNotPermitted.New()
	}
	if f.FstoreFileId == "" {
		rail.Errorf("File %v doesn't have mini-fstore file_id", req.FileKey)
		return "", errs.NewErrf("File cannot be downloaded, please contact system administrator")
	}

	key, err := newZipEntryTokenDeps().mintKey(rail, f.FstoreFileId, *req.Index, req.Password)
	if err != nil {
		// keep mini-fstore's refusal code on the way to the caller
		rail.Warnf("Failed to mint zip entry key, fileKey: %v, index: %v, %v", req.FileKey, *req.Index, err)
		return "", err
	}
	rail.Infof("Minted zip entry key for fileKey: %v, index: %v", req.FileKey, *req.Index)
	return key, nil
}
