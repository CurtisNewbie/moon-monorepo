package fstore

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/mini-fstore/internal/config"
	"github.com/curtisnewbie/miso/errs"
	"github.com/curtisnewbie/miso/middleware/dbquery"
	"github.com/curtisnewbie/miso/middleware/mysql"
	"github.com/curtisnewbie/miso/middleware/redis"
	"github.com/curtisnewbie/miso/miso"
	"github.com/curtisnewbie/miso/util/atom"
	"github.com/curtisnewbie/miso/util/json"
	"github.com/curtisnewbie/miso/util/osutil"
	"github.com/curtisnewbie/miso/util/pair"
	"github.com/curtisnewbie/miso/util/randutil"
	"github.com/curtisnewbie/miso/util/slutil"
	"github.com/curtisnewbie/miso/util/snowflake"
	"github.com/curtisnewbie/miso/util/strutil"
	"github.com/shirou/gopsutil/disk"
	"github.com/spf13/cast"
	"gorm.io/gorm"
)

const (
	GbUnit uint64 = MbUnit * 1024
	MbUnit uint64 = KbUnit * 1024
	KbUnit uint64 = 1024
)

const (
	FileIdPrefix = "file_" // prefix of file_id

	PdelStrategyDirect = "direct" // file delete strategy - direct
	PdelStrategyTrash  = "trash"  // file delete strategy - trash

	serverMaintainanceKey = "mini-fstore:maintenance"
)

var (
	ErrFileNotFound      = api.ErrFileNotFound
	ErrFileDeleted       = api.ErrFileDeleted
	ErrServerMaintenance = errs.NewErrf("Server in maintenance, please try again later").WithCode("SERVER_MAINTENANCE")
	ErrUnknownError      = errs.NewErrf("Unknown error").WithCode(api.UnknownError)
	ErrFileIdRequired    = errs.NewErrf("fileId is required").WithCode(api.InvalidRequest)
	ErrFilenameRequired  = errs.NewErrf("filename is required").WithCode(api.InvalidRequest)
	ErrNotZipFile        = errs.NewErrf("Not a zip file").WithCode(api.IllegalFormat)

	fileIdExistCache = redis.NewRCache[string]("fstore:fileid:exist:v1:",
		redis.RCacheConfig{
			Exp:    10 * time.Minute,
			NoSync: true,
		},
	)

	storageUsageCache = miso.NewTTLCache[[]StorageUsageInfo](time.Second*10, 1)

	serverMaintainanceTicker *miso.TickRunner = nil
)

type ByteRange struct {
	zero  bool  // whether the byte range is not specified (so called, zero value)
	Start int64 // start of byte range (inclusive)
	End   int64 // end of byte range (inclusive)
}

func (br ByteRange) Size() int64 {
	if br.IsZero() {
		return 0
	}
	return br.End - br.Start + 1
}

func (br ByteRange) IsZero() bool {
	return br.zero
}

func ZeroByteRange() ByteRange {
	return ByteRange{true, -1, -1}
}

type CachedFile struct {
	FileId string `json:"fileId"`
	Name   string `json:"name"`
	// ZipIndex is set only on an entry key: the central-directory position the
	// key is scoped to.
	ZipIndex *int `json:"zipIndex,omitempty"`
	// Password is set only on an entry key whose entry must be decrypted. The
	// payload keeps the real value, because the download decrypts with it; the
	// request types mask it elsewhere. It is never logged, returned or refreshed.
	Password string `json:"password,omitempty"`
}

type PDelFileOp interface {
	/*
		Delete file for the given fileId.

		Implmentation should detect whether the file still exists before undertaking deletion.
		If file has been deleted, nil error should be returned
	*/
	delete(r miso.Rail, fileId string) error
}

// The 'direct' implementation of of PDelFileOp, files are deleted directly
type PDelFileDirectOp struct {
}

func (p PDelFileDirectOp) delete(rail miso.Rail, fileId string) error {
	// symbolink file is of course not found, attempting to remove it is harmless
	file := GenStoragePath(fileId)
	er := os.Remove(file)
	if er != nil {
		if os.IsNotExist(er) {
			rail.Infof("File has been deleted, file: %s", file)
			return nil
		}

		rail.Errorf("Failed to delete file, file: %s, %v", file, er)
		return er
	}

	return nil
}

// The 'trash' implementation of of PDelFileOp, files are deleted directly
type PDelFileTrashOp struct {
}

func (p PDelFileTrashOp) delete(rail miso.Rail, fileId string) error {
	// symbolink file is of course not found, attempting to move it is harmless
	frm := GenStoragePath(fileId)
	to := GenTrashPath(fileId)

	if e := os.Rename(frm, to); e != nil {
		if os.IsNotExist(e) {
			rail.Infof("File has been deleted, file: %s", frm)
			return nil
		}
		return fmt.Errorf("failed to rename file from %s, to %s, %v", frm, to, e)
	}

	rail.Infof("Renamed file from %s, to %s", frm, to)
	return nil
}

type File struct {
	Id         int64      `json:"id"`
	FileId     string     `json:"fileId"`
	Link       string     `json:"-"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Size       int64      `json:"size"`
	Md5        string     `json:"md5"`
	Sha1       string     `json:"sha1"`
	UplTime    atom.Time  `json:"uplTime"`
	LogDelTime *atom.Time `json:"logDelTime"`
	PhyDelTime *atom.Time `json:"phyDelTime"`
}

// Check whether current file is of zero value
func (f *File) IsZero() bool {
	return f.Id <= 0
}

// Check if the file is deleted already
func (f *File) IsDeleted() bool {
	return f.Status != api.FileStatusNormal
}

// Check if the file is logically already
func (f *File) IsLogiDeleted() bool {
	return f.Status == api.FileStatusLogicDel
}

// Return the actual storage path including symbolic link.
//
// A file could be a symbolic link to another file (using field f.Link).
//
// Be cautious if this path is used to delete/remove files (i.e., it shouldn't).
func (f *File) StoragePath() string {
	dfileId := f.FileId
	if f.Link != "" {
		dfileId = f.Link
	}
	return GenStoragePath(dfileId)
}

// Generate random file_id
func GenFileId() string {
	return snowflake.IdPrefix(FileIdPrefix)
}

// Initialize storage dir
//
// Property `fstore.storage.dir` is used
func InitStorageDir(rail miso.Rail) error {
	dir := miso.GetPropStr(config.PropStorageDir)
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	err := os.MkdirAll(dir, os.ModePerm)
	if err != nil {
		return fmt.Errorf("failed to MkdirAll, %v", err)
	}
	return nil
}

// Initialize trash dir
//
// Property `fstore.trash.dir` is used
func InitTrashDir(rail miso.Rail) error {
	dir := miso.GetPropStr(config.PropTrashDir)
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}

	err := os.MkdirAll(dir, os.ModePerm)
	if err != nil {
		return fmt.Errorf("failed to MkdirAll, %v", err)
	}
	return nil
}

// Generate file path
//
// Property `fstore.storage.dir` is used
func GenStoragePath(fileId string) string {
	dir := miso.GetPropStr(config.PropStorageDir)
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	return dir + fileId
}

// Generate file path for trashed file
//
// Property `fstore.trash.dir` is used
func GenTrashPath(fileId string) string {
	dir := miso.GetPropStr(config.PropTrashDir)
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	return dir + fileId
}

func IsInMaintenance(rail miso.Rail) (bool, error) {
	c := redis.GetRedis().Get(rail.Context(), serverMaintainanceKey)
	if c.Err() != nil {
		if redis.IsNil(c.Err()) {
			return false, nil
		}
		return false, c.Err()
	}
	return true, nil
}

func LeaveMaintenance(rail miso.Rail) error {
	serverMaintainanceTicker.Stop()
	c := redis.GetRedis().Del(rail.Context(), serverMaintainanceKey)
	if c.Err() != nil {
		if redis.IsNil(c.Err()) {
			return nil
		}
		rail.Errorf("Failed to delete redis server maintainance flag, %v", c.Err())
		return c.Err()
	}
	return nil
}

func EnterMaintenance(rail miso.Rail) (bool, error) {
	c := redis.GetRedis().SetNX(rail.Context(), serverMaintainanceKey, 1, time.Second*30)
	if c.Err() != nil {
		return false, c.Err()
	}
	if !c.Val() {
		return false, nil
	}

	serverMaintainanceTicker = miso.NewTickRuner(time.Second*5, func() {
		rail := rail.NewCtx().NextSpanId()
		c := redis.GetRedis().SetXX(rail.Context(), serverMaintainanceKey, 1, time.Second*30)
		if c.Err() != nil {
			if !errors.Is(c.Err(), redis.Nil) {
				rail.Errorf("failed to maintain redis server maintenance flag, %v", c.Err())
			}
			return
		}
		rail.Info("Refreshed redis server maintenance flag")
	})
	serverMaintainanceTicker.Start()
	return true, nil
}

/*
List logically deleted files, and based on the configured strategy, deleted them 'physically'.

This func reads property 'fstore.pdelete.strategy'.

If strategy is 'direct', files are deleted directly. If strategy is 'trash' (default),
files are moved to 'trash' directory, which is specified in property 'fstore.trash.dir'

This func should only be used during server maintenance (no one can upload file).
*/
func RemoveDeletedFiles(rail miso.Rail, db *gorm.DB) error {
	ok, err := EnterMaintenance(rail)
	if err != nil {
		return err
	}
	if !ok {
		return errs.NewErrf("Server is already in maintenance")
	}
	defer LeaveMaintenance(rail)

	start := time.Now()
	defer miso.TimeOp(rail, start, "BatchPhyDelFiles")

	before := start.Add(-1 * time.Hour) // only delete files that are logically deleted 1 hour ago
	var minId int = 0
	var l []PendingPhyDelFile
	strat := miso.GetPropStr(config.PropPDelStrategy)
	delFileOp := NewPDelFileOp(strat)

	for {
		if l, err = listPendingPhyDelFiles(rail, db, before, minId); err != nil {
			return fmt.Errorf("failed to listPendingPhyDelFiles, %v", err)
		}
		if len(l) < 1 {
			return nil
		}

		for _, f := range l {
			if e := PhyDelFile(rail, db, f.FileId, delFileOp); e != nil {
				rail.Errorf("Failed to PhyDelFile, strategy: %v, fileId: %s, %v", strat, f.FileId, e)
			}
		}
		minId = l[len(l)-1].Id
		rail.Debugf("BatchPhyDelFiles, minId: %v", minId)
	}
}

type PendingPhyDelFile struct {
	Id     int
	FileId string
}

func listPendingPhyDelFiles(rail miso.Rail, db *gorm.DB, beforeLogDelTime time.Time, minId int) ([]PendingPhyDelFile, error) {
	defer miso.TimeOp(rail, time.Now(), "listPendingPhyDelFiles")

	var l []PendingPhyDelFile
	_, err := dbquery.NewQuery(rail, db).
		Raw("select id, file_id from file where id > ? and status = ? and log_del_time <= ? order by id asc limit 500",
			minId, api.FileStatusLogicDel, beforeLogDelTime).
		Scan(&l)

	if err != nil {
		rail.Errorf("Failed to list LDel files, %v", err)
		return nil, err
	}
	return l, nil
}

func NewPDelFileOp(strategy string) PDelFileOp {
	strategy = strings.ToLower(strategy)
	switch strategy {
	case PdelStrategyDirect:
		return PDelFileDirectOp{}
	case PdelStrategyTrash:
		return PDelFileTrashOp{}
	default:
		return PDelFileTrashOp{}
	}
}

func FastCheckFileExists(rail miso.Rail, fileId string) error {
	exists, err := fileIdExistCache.GetValElse(rail, fileId, func() (string, error) {
		exists, err := CheckFileExists(fileId)
		if err != nil {
			return "", err
		}
		if exists {
			return "Y", nil
		}
		return "N", nil
	})
	if err != nil {
		return err
	}
	if exists != "Y" {
		return ErrFileNotFound.New()
	}
	return nil
}

// Create random file key for the file
func RandFileKey(rail miso.Rail, name string, fileId string) (string, error) {
	if err := FastCheckFileExists(rail, fileId); err != nil {
		return "", err
	}
	return randFileKey(rail, name, fileId, nil, "")
}

// zipIndex is nil for a whole-file key. password is set only on an entry key
// whose entry must be decrypted; it does not change the key's life. The payload
// keeps the password itself: the raw download decrypts with it.
func randFileKey(rail miso.Rail, name string, fileId string, zipIndex *int, password api.ZipPassword) (string, error) {
	fk := randutil.ERand(30)
	sby, em := json.WriteJson(CachedFile{Name: name, FileId: fileId, ZipIndex: zipIndex, Password: string(password)})
	if em != nil {
		return "", errs.Wrapf(em, "failed to marshal to CachedFile")
	}
	if err := redis.Set(rail, "fstore:file:key:"+fk, string(sby), fileKeyTTL); err != nil {
		return "", errs.Wrapf(err, "failed to cache the generated file key")
	}
	return fk, nil
}

// Every key, whether it carries a password or not, expires after thirty minutes.
const fileKeyTTL = 30 * time.Minute

// Refresh file key's expiration
func RefreshFileKeyExp(rail miso.Rail, fileKey string) error {
	c := redis.GetRedis().Expire(rail.Context(), "fstore:file:key:"+fileKey, fileKeyTTL)
	if c.Err() != nil {
		rail.Warnf("Failed to refresh file key expiration, fileKey: %v, %v", fileKey, c.Err())
		return fmt.Errorf("failed to refresh key expiration, %v", c.Err())
	}
	return nil
}

// Resolve CachedFile for the given fileKey
func ResolveFileKey(rail miso.Rail, fileKey string) (bool, CachedFile) {
	var cf CachedFile
	c := redis.GetRedis().Get(rail.Context(), "fstore:file:key:"+fileKey)
	if c.Err() != nil {
		if errors.Is(c.Err(), redis.Nil) {
			rail.Infof("FileKey not found, %v", fileKey)
		} else {
			rail.Errorf("Failed to find fileKey, %v", c.Err())
		}
		return false, cf
	}

	eu := json.ParseJson([]byte(c.Val()), &cf)
	if eu != nil {
		rail.Errorf("Failed to unmarshal fileKey, %s, %v", fileKey, c.Err())
		return false, cf
	}
	return true, cf
}

// Serve file content with correct HTTP Range semantics.
func ServeFileContent(w http.ResponseWriter, r *http.Request, ff DFile) error {
	f, eo := os.Open(ff.StoragePath())
	if eo != nil {
		return errs.Wrapf(eo, "failed to open file")
	}
	defer f.Close()

	fi, es := f.Stat()
	if es != nil {
		return errs.Wrapf(es, "failed to stat file")
	}

	if ct := streamContentType(ff.Name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, ff.Name, fi.ModTime(), f)
	return nil
}

// Content-Type for streamed files, deterministic across platforms.
func streamContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".ogg", ".ogv":
		return "video/ogg"
	}
	return mime.TypeByExtension(filepath.Ext(name))
}

// Stream file by a generated random file key
func StreamFileKey(rail miso.Rail, w http.ResponseWriter, r *http.Request, fileKey string) error {
	ok, cachedFile := ResolveFileKey(rail, fileKey)
	if !ok {
		return ErrFileNotFound.New()
	}

	ff, err := findDFile(cachedFile.FileId)
	if err != nil {
		return ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", cachedFile.FileId, err)
	}
	if ff.IsDeleted() {
		return ErrFileDeleted.New()
	}

	// an entry key addresses decompressed bytes, so range serving has no meaning
	if cachedFile.ZipIndex != nil {
		return errs.ErrIllegalArgument.WithInternalMsg("fileKey %v is scoped to zip entry %v", fileKey, *cachedFile.ZipIndex)
	}

	if e := RefreshFileKeyExp(rail, fileKey); e != nil {
		return e
	}

	return ServeFileContent(w, r, ff)
}

// Download file by a generated random file key
func DownloadFileKey(rail miso.Rail, w http.ResponseWriter, fileKey string) error {
	ok, cachedFile := ResolveFileKey(rail, fileKey)
	if !ok {
		return ErrFileNotFound.New()
	}

	dname := cachedFile.Name
	inclName := dname == ""

	ff, err := findDFile(cachedFile.FileId)
	if err != nil {
		return ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", cachedFile.FileId, err)
	}
	if ff.IsDeleted() {
		return ErrFileDeleted.New()
	}

	// an entry key serves only that entry, decompressed
	if cachedFile.ZipIndex != nil {
		return downloadZipEntryKey(w, ff, *cachedFile.ZipIndex, cachedFile.Password)
	}

	if inclName {
		dname = ff.Name
	}

	headers := w.Header()
	headers.Set("Content-Length", strconv.FormatInt(ff.Size, 10))
	headers.Set("Content-Disposition", "attachment; filename=\""+dname+"\"")

	return TransferFile(rail, w, ff, ZeroByteRange())
}

// Download file by file_id
func DownloadFile(rail miso.Rail, w http.ResponseWriter, fileId string) error {
	if fileId == "" {
		return ErrFileNotFound
	}
	ff, err := findDFile(fileId)
	if err != nil {
		return ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", fileId, err)
	}
	if ff.IsDeleted() {
		return ErrFileDeleted
	}
	headers := w.Header()
	headers.Set("Content-Length", strconv.FormatInt(ff.Size, 10))
	headers.Set("Content-Disposition", "attachment; filename="+url.QueryEscape(ff.Name))

	return TransferFile(rail, w, ff, ZeroByteRange())
}

func TransferWholeFile(rail miso.Rail, w io.Writer, fileId string) error {
	ff, err := findDFile(fileId)
	if err != nil {
		return ErrFileNotFound.WithInternalMsg("findDFile failed, fileId: %v, %v", fileId, err)
	}
	if ff.IsDeleted() {
		return ErrFileDeleted
	}
	return TransferFile(rail, w, ff, ZeroByteRange())
}

// Transfer file
func TransferFile(rail miso.Rail, w io.Writer, ff DFile, br ByteRange) error {
	p := ff.StoragePath()
	rail.Debugf("Transferring file '%s', path: '%s'", ff.FileId, p)

	// open the file
	f, eo := os.Open(p)
	if eo != nil {
		return fmt.Errorf("failed to open file, %v, %w", eo, ErrFileNotFound)
	}
	defer f.Close()

	var et error
	if br.IsZero() {
		// transfer the whole file
		_, et = io.Copy(w, f)
	} else {
		// jump to start, only transfer a byte range
		if br.Start > 0 {
			_, et = f.Seek(br.Start, io.SeekStart)
			if et != nil {
				return et
			}
		}
		_, et = io.CopyN(w, f, br.Size())
	}
	return et
}

func NewUploadLock(rail miso.Rail, filename string, size int64, md5 string) *redis.RLock {
	return redis.NewRLockf(rail, "mini-fstore:upload:lock:%v:%v:%v", filename, size, md5)
}

func UploadLocalFile(rail miso.Rail, path string, filename string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("failed to open file: %v, %w", path, err)
	}
	defer f.Close()
	return UploadFile(rail, f, filename)
}

// Upload file and create file record for it
//
// return fileId or any error occured
func UploadFile(rail miso.Rail, rd io.Reader, filename string) (string, error) {
	{
		yes, err := IsInMaintenance(rail)
		if err != nil {
			return "", err
		}
		if yes {
			return "", ErrServerMaintenance
		}
	}

	fileId := GenFileId()
	target := GenStoragePath(fileId)

	rail.Infof("Generated filePath '%s' for fileId '%s'", target, fileId)

	f, ce := os.Create(target)
	if ce != nil {
		return "", fmt.Errorf("failed to create local file, %v", rail)
	}
	defer f.Close()

	size, checksum, ecp := CopyChkSum(rd, f)
	if ecp != nil {
		return "", fmt.Errorf("failed to transfer to local file, %v", ecp)
	}
	md5 := checksum["md5"].Hex
	sha1 := checksum["sha1"].Hex

	rlock := NewUploadLock(rail, filename, size, md5)
	if err := rlock.Lock(); err != nil {
		return "", fmt.Errorf("failed to obtain lock, %v", err)
	}
	defer rlock.Unlock()

	duplicateFileId, err := FindDuplicateFile(rail, mysql.GetMySQL(), size, sha1)
	if err != nil {
		return "", fmt.Errorf("failed to find duplicate file, %v", err)
	}

	// same file is found, save the symbolic link to the previous file instead
	link := ""
	if duplicateFileId != "" {
		os.Remove(target)
		link = duplicateFileId
	}

	// sync, make sure the file is fully flushed to disk
	if err := f.Sync(); err != nil {
		return "", miso.ErrUnknownError.Wrapf(err, "failed to sync file, filename: %v, target: %v", filename, target)
	}

	ecf := CreateFileRec(rail, CreateFile{
		FileId: fileId,
		Name:   filename,
		Size:   size,
		Md5:    md5,
		Sha1:   sha1,
		Link:   link,
	})
	return fileId, ecf
}

type CreateFile struct {
	FileId string
	Link   string
	Name   string
	Size   int64
	Md5    string
	Sha1   string
}

// Create file record
func CreateFileRec(rail miso.Rail, c CreateFile) error {
	f := File{
		FileId:  c.FileId,
		Name:    c.Name,
		Status:  api.FileStatusNormal,
		Size:    c.Size,
		Md5:     c.Md5,
		Sha1:    c.Sha1,
		Link:    c.Link,
		UplTime: atom.Now(),
	}
	t := mysql.GetMySQL().Table("file").Omit("Id", "DelTime").Create(&f)
	if t.Error != nil {
		return t.Error
	}
	rail.Infof("Created file record: fileId: %v, name: %v, link: %v", f.FileId, f.Name, f.Link)
	return nil
}

func FindDuplicateFile(rail miso.Rail, db *gorm.DB, size int64, sha1 string) (string, error) {
	var fileId string
	_, err := dbquery.NewQuery(rail, db).
		Table("file").
		Select("file_id").
		Where("sha1 = ?", sha1).
		Where("status in (?, ?)", api.FileStatusNormal, api.FileStatusLogicDel).
		Where("size = ?", size).
		Limit(1).
		Scan(&fileId)
	if err != nil {
		return "", fmt.Errorf("failed to query duplicate file in db, %v", err)
	}
	return fileId, nil
}

func CheckFileExists(fileId string) (bool, error) {
	var id int
	_, err := dbquery.NewQuery(dbquery.GetDB()).
		Raw("select id from file where file_id = ? and status = 'NORMAL'", fileId).Scan(&id)
	if err != nil {
		return false, fmt.Errorf("failed to select file from DB, %w", err)
	}
	return id > 0, nil
}

func CheckAllNormalFiles(fileIds []string) (bool, error) {
	// slutil.Distinct pads its result with empty strings in this miso version,
	// so dedupe the request explicitly before counting.
	distinct := slutil.DistinctStrBy(fileIds, func(id string) string { return id })
	if len(distinct) == 0 {
		return true, nil
	}
	cnt, err := dbquery.NewQuery(dbquery.GetDB()).
		Table("file").
		Where("file_id in ?", distinct).
		Where("status = ?", api.FileStatusNormal).
		Count()
	if err != nil {
		return false, errs.Wrapf(err, "failed to count normal files")
	}
	return cnt == int64(len(distinct)), nil
}

// Find File
func FindFile(rail miso.Rail, db *gorm.DB, fileId string) (File, error) {
	var f File
	_, err := dbquery.NewQuery(rail, db).
		Raw("select * from file where file_id = ?", fileId).
		Scan(&f)
	if err != nil {
		return f, fmt.Errorf("failed to select file from DB, %w", err)
	}
	return f, nil
}

type DFile struct {
	FileId string
	Link   string
	Size   int64
	Status string
	Name   string
}

// Check if the file is deleted already
func (df *DFile) IsDeleted() bool {
	return df.Status != api.FileStatusNormal
}

// Return the actual storage path including symbolic link.
//
// A file could be a symbolic link to another file (using field f.Link).
//
// Be cautious if this path is used to delete/remove files (i.e., it shouldn't).
func (f *DFile) StoragePath() string {
	dfileId := f.FileId
	if f.Link != "" {
		dfileId = f.Link
	}
	return GenStoragePath(dfileId)
}

func findDFile(fileId string) (DFile, error) {
	var df DFile
	t := mysql.GetMySQL().
		Select("file_id, size, status, name, link").
		Table("file").
		Where("file_id = ?", fileId).
		Scan(&df)

	if err := t.Error; err != nil {
		return df, err
	}
	if t.RowsAffected < 1 {
		return df, ErrFileNotFound
	}
	return df, nil
}

// findDFiles loads every DFile record for the given file ids in one query,
// keyed by file id. Ids without a record are absent from the result.
func findDFiles(fileIds []string) (map[string]DFile, error) {
	res := make(map[string]DFile, len(fileIds))
	if len(fileIds) == 0 {
		return res, nil
	}
	var dfs []DFile
	t := mysql.GetMySQL().
		Select("file_id, size, status, name, link").
		Table("file").
		Where("file_id in ?", fileIds).
		Scan(&dfs)
	if t.Error != nil {
		return nil, t.Error
	}
	for _, df := range dfs {
		res[df.FileId] = df
	}
	return res, nil
}

// Delete file logically by changing it's status
func LDelFile(rail miso.Rail, db *gorm.DB, fileId string) error {
	fileId = strings.TrimSpace(fileId)
	if fileId == "" {
		return ErrFileIdRequired
	}

	lock := redis.NewRLock(rail, FileLockKey(fileId))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Unlock()

	f, er := FindFile(rail, db, fileId)
	if er != nil {
		return ErrUnknownError.WithInternalMsg("FindFile failed, %v", er)
	}

	if f.IsZero() {
		return ErrFileNotFound
	}

	if f.IsDeleted() {
		return ErrFileDeleted
	}

	_, err := dbquery.NewQuery(rail, db).Exec("update file set status = ?, log_del_time = ? where file_id = ?", api.FileStatusLogicDel, time.Now(), fileId)
	if err != nil {
		return ErrUnknownError.WithInternalMsg("Failed to update file, %v", err)
	}
	return nil
}

// List logically deleted files
func ListLDelFile(rail miso.Rail, idOffset int64, limit int) ([]File, error) {
	var l []File = []File{}

	t := mysql.GetMySQL().
		Raw("select * from file where id > ? and status = ? limit ?", idOffset, api.FileStatusLogicDel, limit).
		Scan(&l)
	if t.Error != nil {
		return nil, fmt.Errorf("failed to list logically deleted files, %v", t.Error)
	}

	return l, nil
}

// Mark file as physically deleted by changing it's status
func PhyDelFile(rail miso.Rail, db *gorm.DB, fileId string, op PDelFileOp) error {
	fileId = strings.TrimSpace(fileId)
	if fileId == "" {
		return ErrFileIdRequired
	}

	_, e := redis.RLockRun(rail, FileLockKey(fileId), func() (any, error) {

		f, er := FindFile(rail, db, fileId)
		if er != nil {
			return nil, ErrUnknownError.WithInternalMsg("FindFile failed, %v", er)
		}

		if f.IsZero() {
			return nil, ErrFileDeleted
		}

		if !f.IsLogiDeleted() {
			return nil, nil
		}

		// the file may be pointed by another symbolic file
		// before we delete it, we need to make sure that it's not pointed
		// by other files
		var refId int
		if err := mysql.GetMySQL().
			Raw("select id from file where link = ? and status = ? limit 1", f.FileId, api.FileStatusNormal).
			Scan(&refId).Error; err != nil {
			return nil, fmt.Errorf("failed to check symbolic link, fileId: %v, %v", f.FileId, err)
		}
		if refId > 0 { // link exists, we cannot really delete it
			rail.Infof("File %v is still symbolically linked by other files, cannot be removed yet", fileId)
			return nil, nil
		}

		if ed := op.delete(rail, fileId); ed != nil {
			return nil, ed
		}

		_, err := dbquery.NewQuery(rail, db).
			Exec("update file set status = ?, phy_del_time = ? where file_id = ?", api.FileStatusPhysicDel, time.Now(), fileId)
		if err != nil {
			return nil, ErrUnknownError.WithInternalMsg("Failed to update file, %v", err)
		}

		return nil, nil
	})
	return e
}

// Concatenate file's redis lock key
func FileLockKey(fileId string) string {
	return "fstore:file:" + fileId
}

func SanitizeStorage(rail miso.Rail) error {
	ok, err := EnterMaintenance(rail)
	if err != nil {
		return err
	}
	if !ok {
		return errs.NewErrf("Server is already in maintenance")
	}
	defer LeaveMaintenance(rail)

	dirPath := miso.GetPropStr(config.PropStorageDir)
	files, e := os.ReadDir(dirPath)
	if e != nil {
		if os.IsNotExist(e) {
			return nil
		}
		return fmt.Errorf("failed to read dir, %v", e)
	}
	if !strings.HasSuffix(dirPath, "/") {
		dirPath += "/"
	}

	rail.Infof("Found %v files", len(files))
	threshold := time.Now().Add(-6 * time.Hour)
	for _, f := range files {
		fi, e := f.Info()
		if e != nil {
			return fmt.Errorf("failed to read file info, %v", e)
		}
		fileId := fi.Name()

		// make sure the file is not being uploaded recently, and we don't accidentally 'moved' a new file
		if fi.ModTime().After(threshold) {
			continue
		}

		// check if the file is in database
		f, e := FindFile(rail, mysql.GetMySQL(), fileId)
		if e != nil {
			return fmt.Errorf("failed to find file from db, %v", e)
		}

		if !f.IsZero() {
			continue // valid file
		}

		// file record is not found, file should be moved to trash dir
		frm := dirPath + fileId
		to := GenTrashPath(fileId)

		if miso.GetPropBool(config.PropSanitizeStorageTaskDryRun) { // dry-run
			rail.Infof("Sanitizing storage, (dry-run) will rename file from %s to %s", frm, to)
		} else {
			if e := os.Rename(frm, to); e != nil {
				if os.IsNotExist(e) {
					rail.Infof("File has been deleted, file: %s", frm)
					continue
				}
				rail.Errorf("Sanitizing storage, failed to rename file from %s to %s, %v", frm, to, e)
			}
			rail.Infof("Sanitizing storage, renamed file from %s to %s", frm, to)
		}
	}
	return nil
}

// Trigger unzip file pipeline.
//
// Unzipping is asynchrounous, the unzipped files are saved in mini-fstore, and the final result is replied to the specified event bus.
func TriggerUnzipFilePipeline(rail miso.Rail, db *gorm.DB, req api.UnzipFileReq) error {
	f, e := FindFile(rail, db, req.FileId)
	if e != nil {
		return ErrFileNotFound
	}
	if f.IsDeleted() {
		return ErrFileDeleted
	}

	lname := strings.ToLower(f.Name)
	if !strings.HasSuffix(lname, ".zip") {
		return ErrNotZipFile
	}

	maxDepth := req.MaxDepth
	if maxDepth <= 0 {
		maxDepth = api.DefaultUnzipMaxDepth
	}
	if err := checkZipDepth(f.StoragePath(), maxDepth); err != nil {
		return err
	}

	err := UnzipPipeline.Send(rail, UnzipFileEvent{
		FileId:          req.FileId,
		ReplyToEventBus: req.ReplyToEventBus,
		Extra:           req.Extra,
	})
	if err != nil {
		return fmt.Errorf("failed to send event, req: %+v, %v", req, err)
	}
	return nil
}

// deepestZipEntryDepth returns the number of path segments in the deepest file
// entry among names, counted from the unpack target, together with that entry's
// name. Both '/' and '\' separate segments, so an archive packed on another
// platform counts the same tree. Directory entries, marked by a trailing slash,
// are ignored, as are empty segments. A '..' segment counts as any other
// segment. The first entry wins when several share the deepest level. It
// returns 0 and an empty name when there is no file entry.
func deepestZipEntryDepth(names []string) (int, string) {
	deepest, deepestName := 0, ""
	for _, name := range names {
		if strings.HasSuffix(name, "/") {
			continue
		}
		depth := len(strings.FieldsFunc(name, func(r rune) bool {
			return r == '/' || r == '\\'
		}))
		if depth > deepest {
			deepest, deepestName = depth, name
		}
	}
	return deepest, deepestName
}

// zipArchiveDepth reads the archive's central directory, without decompressing
// anything, and returns the depth and name of its deepest file entry.
func zipArchiveDepth(path string) (int, string, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return 0, "", err
	}
	defer r.Close()

	names := make([]string, 0, len(r.File))
	for _, entry := range r.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		names = append(names, entry.Name)
	}
	depth, deepest := deepestZipEntryDepth(names)
	return depth, deepest, nil
}

// checkZipDepth refuses an archive whose deepest file entry sits deeper than
// maxDepth, and an archive that cannot be read at all.
func checkZipDepth(path string, maxDepth int) error {
	depth, deepest, err := zipArchiveDepth(path)
	if err != nil {
		return errs.NewErrfCode(api.IllegalFormat, "Zip file cannot be read").
			WithInternalMsg("failed to open zip file, %v", err)
	}
	if depth > maxDepth {
		return errs.NewErrfCode(api.ZipTooDeep,
			"Zip file is nested too deeply, max depth: %v, deepest entry: %v", maxDepth, deepest).
			WithInternalMsg("zip file is nested %v levels deep, max depth: %v, deepest entry: %v, path: %v",
				depth, maxDepth, deepest, path)
	}
	return nil
}

// newUnzipTempDir creates the temp dir the zip entries are extracted into. The
// dir must be owner-traversable (0755), a file mode such as 0666 leaves it
// without the execute bit and every extraction into it fails with EACCES.
func newUnzipTempDir(fileId string) (string, error) {
	tempDir := miso.GetPropStr(config.PropTempDir) + "/" + fileId + "_" + randutil.RandNum(5)
	if err := osutil.MkdirAll(tempDir); err != nil {
		return "", fmt.Errorf("failed to MkdirAll for tempDir %v, %w", tempDir, err)
	}
	return tempDir, nil
}

func UnzipFile(rail miso.Rail, db *gorm.DB, evt UnzipFileEvent) ([]SavedZipEntry, error) {
	defer miso.TimeOp(rail, time.Now(), fmt.Sprintf("Unzip file %v", evt.FileId))

	rail.Infof("About to unpack zip file, fileId: %v", evt.FileId)
	f, e := FindFile(rail, db, evt.FileId)
	if e != nil {
		rail.Infof("file is not found, %v", evt.FileId)
		return nil, nil
	}
	if f.IsDeleted() {
		rail.Infof("file is deleted, %v", evt.FileId)
		return nil, nil
	}

	lname := strings.ToLower(f.Name)
	if !strings.HasSuffix(lname, ".zip") {
		rail.Infof("file is not a zip file, %v", evt.FileId)
		return nil, nil
	}

	tempDir, err := newUnzipTempDir(evt.FileId)
	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(tempDir)
	rail.Infof("Made temp dir: %v", tempDir)

	entries, err := UnpackZip(rail, f, tempDir)
	if err != nil {
		return nil, fmt.Errorf("failed to unzip file, fileId: %v, filename: %v, %v", f.FileId, f.Name, err)
	}
	rail.Infof("Unpacked file %v (%v), entries: %+v", f.FileId, f.Name, entries)

	saved, err := SaveZipFiles(rail, db, entries)
	rail.Infof("Saved zip entries %v (%v), saved: %+v, err: %v", f.FileId, f.Name, saved, err)
	return saved, err
}

type UnpackedZipEntry struct {
	Md5  string
	Sha1 string
	Name string
	Path string
	Size int64
}

func UnpackZip(rail miso.Rail, f File, tempDir string) ([]UnpackedZipEntry, error) {
	zipPath := f.StoragePath()
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open zip file, %w", err)
	}
	defer r.Close()

	// guessing that most of the time we have at least 15 entries in a zip
	entries := make([]UnpackedZipEntry, 0, 15)

	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			// directory entries are never created: the tree is rebuilt from the files' paths
			continue
		}

		entryReader, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("failed to open zip entry file %v, %w", f.Name, err)
		}

		tempPath := tempDir + "/" + snowflake.IdPrefix("ZIPENTRY")
		tempFile, err := osutil.OpenRWFile(tempPath)
		if err != nil {
			return nil, fmt.Errorf("failed to create temp file for zip entry file, %v, %w", f.Name, err)
		}

		// copy from zip entry to temp file
		size, checksum, err := CopyChkSum(entryReader, tempFile)

		entryReader.Close()
		tempFile.Close()

		if err != nil {
			return nil, fmt.Errorf("failed to copy entry file to temp file, %v, %w", f.Name, err)
		}
		md5 := checksum["md5"].Hex
		sha1 := checksum["sha1"].Hex

		entries = append(entries, UnpackedZipEntry{
			Name: f.Name,
			Md5:  md5,
			Sha1: sha1,
			Size: size,
			Path: tempPath,
		})
	}
	return entries, nil
}

func SaveZipFiles(rail miso.Rail, db *gorm.DB, entries []UnpackedZipEntry) ([]SavedZipEntry, error) {
	saved := make([]SavedZipEntry, 0, len(entries))
	for _, et := range entries {
		ent, err := SaveZipFile(rail, db, et)
		if err != nil {
			return nil, fmt.Errorf("failed to save zip entry file, entry: %+v, %v", et, err)
		}
		rail.Infof("Saved entry file %v to %v", et.Name, ent)
		saved = append(saved, ent)
	}
	return saved, nil
}

type SavedZipEntry struct {
	Md5    string
	Name   string
	Size   int64
	FileId string
}

func SaveZipFile(rail miso.Rail, db *gorm.DB, entry UnpackedZipEntry) (SavedZipEntry, error) {
	rlock := NewUploadLock(rail, entry.Name, entry.Size, entry.Md5)
	if err := rlock.Lock(); err != nil {
		return SavedZipEntry{}, fmt.Errorf("failed to obtain lock, %v", err)
	}
	defer rlock.Unlock()

	duplicateFileId, err := FindDuplicateFile(rail, db, entry.Size, entry.Sha1)
	if err != nil {
		return SavedZipEntry{}, fmt.Errorf("failed to find duplicate file, %v", err)
	}

	fileId := GenFileId()
	link := ""
	if duplicateFileId != "" {
		// same file is found, save the symbolic link to the previous file instead
		// the temporary entry file will be removed anyway
		link = duplicateFileId
		rail.Infof("Found duplicate upload, create symbolic link for %v to %v", entry.Name, duplicateFileId)
	} else {
		// file is not found, move the zip entry file to the storage directory
		storagePath := GenStoragePath(fileId)
		err := os.Rename(entry.Path, storagePath)
		if err != nil {
			return SavedZipEntry{}, fmt.Errorf("failed to move zip entry file from %v to %v, %v", entry.Path, storagePath, err)
		}
	}

	err = CreateFileRec(rail, CreateFile{
		FileId: fileId,
		Name:   entry.Name,
		Size:   entry.Size,
		Md5:    entry.Md5,
		Sha1:   entry.Sha1,
		Link:   link,
	})
	if err != nil {
		return SavedZipEntry{}, fmt.Errorf("failled to create file record for zip entry, %v", err)
	}

	return SavedZipEntry{
		Md5:    entry.Md5,
		Name:   entry.Name,
		Size:   entry.Size,
		FileId: fileId,
	}, err
}

func ComputeFilesChecksum(rail miso.Rail, db *gorm.DB) error {
	ok, err := EnterMaintenance(rail)
	if err != nil {
		return err
	}
	if !ok {
		return errs.NewErrf("Server is already in maintenance")
	}
	defer LeaveMaintenance(rail)

	rail.Info("Running ComputeFilesChecksum maintainance operation")

	type ComputingFile struct {
		Id     int
		FileId string
		Link   string
	}

	lastId := 0
	listFiles := func(lastId int) ([]ComputingFile, error) {
		var cfs []ComputingFile
		_, err := dbquery.NewQuery(rail, db).
			Raw(`SELECT id, file_id, link FROM file WHERE id > ? AND status in (?, ?) AND sha1 = "" ORDER BY id ASC LIMIT 500`,
				lastId, api.FileStatusLogicDel, api.FileStatusNormal).Scan(&cfs)
		if err != nil {
			err = fmt.Errorf("failed to list files missing sha1 checksum, %v", err)
		}
		return cfs, err
	}

	for {
		files, err := listFiles(lastId)
		if err != nil {
			return err
		}
		if len(files) < 1 {
			return nil
		}
		lastId = files[len(files)-1].Id

		for _, f := range files {
			p := FileStoragePath(f.FileId, f.Link)
			sha1, err := ChkSumSha1(p)
			if err == nil && sha1 != "" {
				if _, er := dbquery.NewQuery(rail, db).Exec(`UPDATE file set sha1 = ? WHERE id = ?`, sha1, f.Id); er != nil {
					return fmt.Errorf("failed to update file sha1 checksum, id: %v, %v", f.Id, err)
				} else {
					rail.Infof("Updated sha1: %v to id: %v, fileId: %v", sha1, f.Id, f.FileId)
				}
			} else {
				rail.Errorf("Failed to generate sha1 checksum, %#v, path: %v, %v", f, p, err)
			}
		}
	}
}

func FileStoragePath(fileId, link string) string {
	dfileId := fileId
	if link != "" {
		dfileId = link
	}
	return GenStoragePath(dfileId)
}

type StorageInfo struct {
	Volumns []VolumnInfo `json:"volumns"`
}

type VolumnInfo struct {
	Mounted         string  `json:"mounted"`
	Total           uint64  `json:"total"`
	Used            uint64  `json:"used"`
	Available       uint64  `json:"available"`
	UsedPercent     float64 `json:"usedPercent"`
	TotalText       string  `json:"totalText"`
	UsedText        string  `json:"usedText"`
	AvailableText   string  `json:"availableText"`
	UsedPercentText string  `json:"usedPercentText"`
}

func LoadStorageInfo() StorageInfo {
	si := StorageInfo{}
	parts, _ := disk.Partitions(false)
	for _, p := range parts {
		device := p.Mountpoint
		if strings.HasPrefix(device, "/System/Volumes") {
			continue // for macos
		}
		us, _ := disk.Usage(device)
		if us.Total == 0 {
			continue
		}
		if p.Fstype == "devfs" {
			continue
		}
		v := VolumnInfo{
			Mounted:         p.Mountpoint,
			Total:           us.Total,
			Used:            us.Used,
			Available:       us.Free,
			UsedPercent:     us.UsedPercent,
			TotalText:       readableBytes(us.Total),
			UsedText:        readableBytes(us.Used),
			AvailableText:   readableBytes(us.Free),
			UsedPercentText: fmt.Sprintf("%2.f%%", us.UsedPercent),
		}
		si.Volumns = append(si.Volumns, v)
	}
	return si
}

func readableBytes(d uint64) string {
	if d > GbUnit {
		return strutil.FmtFloat(float64(d)/float64(GbUnit), 0, 2) + " gb"
	}
	if d > MbUnit {
		return strutil.FmtFloat(float64(d)/float64(MbUnit), 0, 2) + " mb"
	}
	if d > KbUnit {
		return strutil.FmtFloat(float64(d)/float64(KbUnit), 0, 2) + " kb"
	}
	return cast.ToString(d) + " bytes"
}

type StorageUsageInfo struct {
	Type     string `json:"type"`
	Path     string `json:"path"`
	Used     uint64 `json:"used"`
	UsedText string `json:"usedText"`
}

func LoadStorageUsageInfoCached(rail miso.Rail) ([]StorageUsageInfo, error) {
	v, ok := storageUsageCache.Get("LOCAL", func() ([]StorageUsageInfo, bool) {
		sui, err := LoadStorageUsageInfo(rail)
		if err != nil {
			rail.Errorf("Failed to load storage usage, %v", err)
			return nil, false
		}
		return sui, true
	})
	if !ok {
		return nil, errs.NewErrf("Load storage usage failed")
	}
	return v, nil
}

func LoadStorageUsageInfo(rail miso.Rail) ([]StorageUsageInfo, error) {
	rail.Info("Walking through storage directory for usage info")
	sui := make([]StorageUsageInfo, 0, 2)
	props := []pair.Pair[string, any]{
		{Left: "Trash Directory", Right: config.PropTrashDir},
		{Left: "Storage Directory", Right: config.PropStorageDir},
		{Left: "Temporary Directory", Right: config.PropTempDir},
	}
	for _, p := range props {
		prop := p.Right.(string)
		td := miso.GetPropStr(prop)
		if td != "" {
			si, err := readDirSize(rail, td)
			if err != nil {
				return nil, err
			}
			si.Type = p.Left
			sui = append(sui, si)
		}
	}
	return sui, nil
}

func readDirSize(rail miso.Rail, n string) (StorageUsageInfo, error) {
	u, err := doReadDirSize(n)
	if err != nil {
		rail.Errorf("Read dir size failed, %v", err)
		return StorageUsageInfo{}, err
	}
	return StorageUsageInfo{
		Path:     n,
		Used:     u,
		UsedText: readableBytes(u),
	}, nil
}

func doReadDirSize(path string) (uint64, error) {
	var size uint64
	err := filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			size += uint64(info.Size())
		}
		return err
	})
	return size, err
}

type MaintenanceStatus struct {
	UnderMaintenance bool `json:"underMaintenance"`
}

func CheckMaintenanceStatus() (MaintenanceStatus, error) {
	cmd := redis.GetRedis().Exists(context.Background(), serverMaintainanceKey)
	if cmd.Err() != nil {
		return MaintenanceStatus{}, cmd.Err()
	}
	return MaintenanceStatus{
		UnderMaintenance: cmd.Val() > 0,
	}, nil
}
