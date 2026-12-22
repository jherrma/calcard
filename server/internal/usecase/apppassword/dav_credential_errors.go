package apppassword

import "errors"

// ErrDAVCredentialNotFound is returned by the CalDAV and CardDAV revoke use
// cases for a credential that is unknown, already revoked or another user's.
// Any other revoke error is a server failure.
var ErrDAVCredentialNotFound = errors.New("credential not found")

// ErrDAVCredentialInternal marks a server-side failure while creating a CalDAV
// or CardDAV credential. Its text is for the log only (500); every other create
// error is a message for the caller.
var ErrDAVCredentialInternal = errors.New("credential could not be created")
