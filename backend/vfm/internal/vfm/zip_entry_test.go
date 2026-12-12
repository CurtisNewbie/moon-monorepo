package vfm

// Seam: zip entry token handler with a faked mini-fstore client. Access rules,
// row state and the refusal codes mini-fstore returns are asserted through the
// handler.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	fstore "github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/flow"
	"github.com/curtisnewbie/miso/miso"
	"github.com/curtisnewbie/miso/util/randutil"
	"gorm.io/gorm"
)

type zipEntryTokenMint struct {
	FileId   string
	Index    int
	Password fstore.ZipPassword
}

type zipEntryTokenFake struct {
	key   string
	err   error
	mints []zipEntryTokenMint
}

func (f *zipEntryTokenFake) deps() zipEntryTokenDeps {
	return zipEntryTokenDeps{
		mintKey: func(_ miso.Rail, fileId string, index int, password fstore.ZipPassword) (string, error) {
			f.mints = append(f.mints, zipEntryTokenMint{FileId: fileId, Index: index, Password: password})
			if f.err != nil {
				return "", f.err
			}
			return f.key, nil
		},
	}
}

func callZipEntryTokenHandler(t *testing.T, db *gorm.DB, fileKey string, index int, user flow.User, fake *zipEntryTokenFake) (string, error) {
	t.Helper()
	return callZipEntryTokenHandlerWithPassword(t, db, fileKey, index, "", user, fake)
}

func callZipEntryTokenHandlerWithPassword(t *testing.T, db *gorm.DB, fileKey string, index int, password fstore.ZipPassword, user flow.User, fake *zipEntryTokenFake) (string, error) {
	t.Helper()
	old := newZipEntryTokenDeps
	newZipEntryTokenDeps = fake.deps
	t.Cleanup(func() { newZipEntryTokenDeps = old })
	return ApiGenZipEntryToken(miso.EmptyRail(), db, ZipEntryTokenReq{FileKey: fileKey, Index: &index, Password: password}, user)
}

// grantContainingVFolder makes userNo a granted user of a vfolder that holds
// fileKey.
func grantContainingVFolder(t *testing.T, db *gorm.DB, fileKey string, userNo string) {
	t.Helper()
	folderNo := "zef-" + randutil.ERand(10)
	if err := db.Exec(`INSERT INTO user_vfolder (user_no, username, folder_no, ownership, granted_by)
		VALUES (?,?,?,?,?)`, userNo, "granted-user", folderNo, VfolderGranted, "owner").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO file_vfolder (folder_no, uuid) VALUES (?,?)`, folderNo, fileKey).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM file_vfolder WHERE folder_no = ?", folderNo)
		db.Exec("DELETE FROM user_vfolder WHERE folder_no = ?", folderNo)
	})
}

// putInUngrantedVFolder puts fileKey in a vfolder nobody is granted access to.
func putInUngrantedVFolder(t *testing.T, db *gorm.DB, fileKey string) {
	t.Helper()
	folderNo := "zef-ungranted-" + randutil.ERand(10)
	if err := db.Exec(`INSERT INTO user_vfolder (user_no, username, folder_no, ownership, granted_by)
		VALUES (?,?,?,?,?)`, "UE_VFOLDER_OWNER", "folder-owner", folderNo, VfolderOwner, "").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO file_vfolder (folder_no, uuid) VALUES (?,?)`, folderNo, fileKey).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM file_vfolder WHERE folder_no = ?", folderNo)
		db.Exec("DELETE FROM user_vfolder WHERE folder_no = ?", folderNo)
	})
}

func TestZipEntryTokenAdmitsFileInOneOfTwoVfolders(t *testing.T) {
	db := testMySQLConn(t)
	fileKey := insertZipPreviewRow(t, db, "UE_OTHER_USER", FileTypeFile, "fs-entry-two-folders", 0)
	putInUngrantedVFolder(t, db, fileKey)
	grantContainingVFolder(t, db, fileKey, testUser().UserNo)
	fake := &zipEntryTokenFake{key: "ek-two-folders"}

	key, err := callZipEntryTokenHandler(t, db, fileKey, 2, testUser(), fake)
	if err != nil {
		t.Fatalf("a file in a granted vfolder was refused because it is also in an ungranted one, %v", err)
	}
	if key != "ek-two-folders" {
		t.Fatalf("key = %q, want %q", key, "ek-two-folders")
	}
	if len(fake.mints) != 1 {
		t.Fatalf("expected 1 mint, got %d", len(fake.mints))
	}
}

func TestZipEntryTokenAdmitsUploader(t *testing.T) {
	db := testMySQLConn(t)
	user := testUser()
	fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeFile, "fs-entry-owner", 0)
	fake := &zipEntryTokenFake{key: "ek-test"}

	key, err := callZipEntryTokenHandler(t, db, fileKey, 3, user, fake)
	if err != nil {
		t.Fatalf("uploader was refused, %v", err)
	}
	if key != "ek-test" {
		t.Fatalf("key = %q, want %q", key, "ek-test")
	}
	if len(fake.mints) != 1 {
		t.Fatalf("expected 1 mint, got %d", len(fake.mints))
	}
	if fake.mints[0].FileId != "fs-entry-owner" || fake.mints[0].Index != 3 {
		t.Fatalf("mint = %+v, want fileId fs-entry-owner index 3", fake.mints[0])
	}
}

func TestZipEntryTokenAdmitsFolderGrantedUser(t *testing.T) {
	db := testMySQLConn(t)
	fileKey := insertZipPreviewRow(t, db, "UE_OTHER_USER", FileTypeFile, "fs-entry-granted", 0)
	grantContainingVFolder(t, db, fileKey, testUser().UserNo)
	fake := &zipEntryTokenFake{key: "ek-granted"}

	key, err := callZipEntryTokenHandler(t, db, fileKey, 0, testUser(), fake)
	if err != nil {
		t.Fatalf("folder-granted user was refused, %v", err)
	}
	if key != "ek-granted" {
		t.Fatalf("key = %q, want %q", key, "ek-granted")
	}
	if len(fake.mints) != 1 {
		t.Fatalf("expected 1 mint, got %d", len(fake.mints))
	}
}

func TestZipEntryTokenRefusesStranger(t *testing.T) {
	db := testMySQLConn(t)
	fileKey := insertZipPreviewRow(t, db, "UE_OTHER_USER", FileTypeFile, "fs-entry-stranger", 0)
	fake := &zipEntryTokenFake{key: "ek-never"}

	key, err := callZipEntryTokenHandler(t, db, fileKey, 0, testUser(), fake)
	if key != "" {
		t.Fatalf("stranger got key %q", key)
	}
	if !errors.Is(err, errs.ErrNotPermitted) {
		t.Fatalf("error = %v, want NOT_PERMITTED", err)
	}
	assertZipEntryErrCode(t, err, errs.ErrCodeNotPermitted)
	if len(fake.mints) != 0 {
		t.Fatalf("stranger reached mini-fstore: %+v", fake.mints)
	}
}

func TestZipEntryTokenMissingRow(t *testing.T) {
	db := testMySQLConn(t)
	fake := &zipEntryTokenFake{key: "ek-never"}

	_, err := callZipEntryTokenHandler(t, db, "zef-missing-"+randutil.ERand(8), 0, testUser(), fake)
	if !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("error = %v, want FILE_NOT_FOUND", err)
	}
	assertZipEntryErrCode(t, err, "FILE_NOT_FOUND")
	if len(fake.mints) != 0 {
		t.Fatalf("a missing row reached mini-fstore: %+v", fake.mints)
	}
}

func TestZipEntryTokenDeletedRow(t *testing.T) {
	db := testMySQLConn(t)
	user := testUser()
	fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeFile, "fs-entry-deleted", 1)
	fake := &zipEntryTokenFake{key: "ek-never"}

	_, err := callZipEntryTokenHandler(t, db, fileKey, 0, user, fake)
	if !errors.Is(err, ErrFileDeleted) {
		t.Fatalf("error = %v, want FILE_DELETED", err)
	}
	assertZipEntryErrCode(t, err, "FILE_DELETED")
	if len(fake.mints) != 0 {
		t.Fatalf("a deleted row reached mini-fstore: %+v", fake.mints)
	}
}

func TestZipEntryTokenRefusesFolderRow(t *testing.T) {
	db := testMySQLConn(t)
	user := testUser()
	fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeDir, "", 0)
	fake := &zipEntryTokenFake{key: "ek-never"}

	_, err := callZipEntryTokenHandler(t, db, fileKey, 0, user, fake)
	if !errors.Is(err, errs.ErrNotPermitted) {
		t.Fatalf("error = %v, want NOT_PERMITTED", err)
	}
	assertZipEntryErrCode(t, err, errs.ErrCodeNotPermitted)
	if len(fake.mints) != 0 {
		t.Fatalf("a folder row reached mini-fstore: %+v", fake.mints)
	}
}

func TestZipEntryTokenSurfacesMiniFstoreRefusals(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{name: "entry not found", err: fstore.ErrZipEntryNotFound, code: fstore.ZipEntryNotFound},
		{name: "illegal format", err: fstore.ErrIllegalFormat, code: fstore.IllegalFormat},
		{name: "file not found", err: fstore.ErrFileNotFound, code: fstore.FileNotFound},
		{name: "file deleted", err: fstore.ErrFileDeleted, code: fstore.FileDeleted},
		{name: "encrypted", err: fstore.ErrZipEntryEncrypted, code: fstore.ZipEntryEncrypted},
		{name: "password required", err: fstore.ErrZipEntryPasswordRequired, code: fstore.ZipEntryPasswordRequired},
		{name: "bad password", err: fstore.ErrZipEntryBadPassword, code: fstore.ZipEntryBadPassword},
	}

	db := testMySQLConn(t)
	user := testUser()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeFile, "fs-entry-refusal", 0)
			fake := &zipEntryTokenFake{err: c.err}

			key, err := callZipEntryTokenHandler(t, db, fileKey, 1, user, fake)
			if key != "" {
				t.Fatalf("refused mint returned key %q", key)
			}
			assertZipEntryErrCode(t, err, c.code)
			if !errors.Is(err, c.err) {
				t.Fatalf("error = %v, want %v", err, c.err)
			}
		})
	}
}

func TestZipEntryTokenRefusesMissingIndex(t *testing.T) {
	prev := newZipEntryTokenDeps
	fake := &zipEntryTokenFake{key: "ek"}
	newZipEntryTokenDeps = fake.deps
	t.Cleanup(func() { newZipEntryTokenDeps = prev })

	_, err := GenZipEntryTkn(miso.EmptyRail(), nil, ZipEntryTokenReq{FileKey: "any"}, testUser())

	assertZipEntryErrCode(t, err, errs.ErrCodeIllegalArgument)
	if len(fake.mints) != 0 {
		t.Fatalf("expected no mint without an index, got %d", len(fake.mints))
	}
}

func TestZipEntryTokenPassesPasswordToMiniFstore(t *testing.T) {
	db := testMySQLConn(t)
	user := testUser()
	fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeFile, "fs-entry-password", 0)
	fake := &zipEntryTokenFake{key: "ek-password"}

	key, err := callZipEntryTokenHandlerWithPassword(t, db, fileKey, 4, "hunter2", user, fake)
	if err != nil {
		t.Fatalf("a password mint was refused, %v", err)
	}
	if key != "ek-password" {
		t.Fatalf("key = %q, want %q", key, "ek-password")
	}
	if strings.Contains(key, "hunter2") {
		t.Fatalf("response echoes the password: %q", key)
	}
	if len(fake.mints) != 1 {
		t.Fatalf("expected 1 mint, got %d", len(fake.mints))
	}
	if fake.mints[0].Password != fstore.ZipPassword("hunter2") {
		t.Fatalf("mint password = %q, want the request's password", fake.mints[0].Password)
	}
	if fake.mints[0].Index != 4 {
		t.Fatalf("mint index = %d, want 4", fake.mints[0].Index)
	}
}

func TestZipEntryTokenMintsWithoutPassword(t *testing.T) {
	db := testMySQLConn(t)
	user := testUser()
	fileKey := insertZipPreviewRow(t, db, user.UserNo, FileTypeFile, "fs-entry-plain", 0)
	fake := &zipEntryTokenFake{key: "ek-plain"}

	if _, err := callZipEntryTokenHandler(t, db, fileKey, 1, user, fake); err != nil {
		t.Fatalf("a passwordless mint was refused, %v", err)
	}
	if len(fake.mints) != 1 {
		t.Fatalf("expected 1 mint, got %d", len(fake.mints))
	}
	if fake.mints[0].Password != "" {
		t.Fatalf("mint password = %q, want none", fake.mints[0].Password)
	}
}

func TestZipEntryTokenReqMasksPassword(t *testing.T) {
	index := 0
	req := ZipEntryTokenReq{FileKey: "file-1", Index: &index, Password: "hunter2"}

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
	if !strings.Contains(string(rendered), `"password":"***"`) {
		t.Fatalf("rendered request does not mask the password: %s", rendered)
	}
}

func assertZipEntryErrCode(t *testing.T, err error, code string) {
	t.Helper()
	m, ok := err.(*errs.MisoErr)
	if !ok || m.Code() != code {
		t.Fatalf("error = %v, want code %q", err, code)
	}
}
