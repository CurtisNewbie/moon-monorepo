package api

const (
	UnknownError         = "UNKNOWN_ERROR"
	InvalidRequest       = "INVALID_REQUEST"
	FileNotFound         = "FILE_NOT_FOUND"
	FileDeleted          = "FILE_DELETED"
	IllegalFormat        = "ILLEGAL_FORMAT"
	ZipTooDeep           = "ZIP_TOO_DEEP"
	ZipEntryNotFound     = "ZIP_ENTRY_NOT_FOUND"
	ZipEntryEncrypted    = "ZIP_ENTRY_ENCRYPTED"
	InvalidAuthorization = "INVALID_AUTHORIZATION"

	ZipEntryPasswordRequired = "ZIP_ENTRY_PASSWORD_REQUIRED"
	ZipEntryBadPassword      = "ZIP_ENTRY_BAD_PASSWORD"
)
