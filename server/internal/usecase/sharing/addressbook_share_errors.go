package sharing

import (
	"context"
	"errors"
	"fmt"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
)

// The address-book share use cases return three kinds of errors the caller may
// see: addressbook.ErrNotFound (404), ErrAddressBookShareNotFound (404) and
// ErrInvalidAddressBookShare (400 with its message). Anything else is a server
// failure: the handler logs it and answers a 500 that does not describe it.

// ErrAddressBookShareNotFound is returned when the share addressed by the URL
// does not exist or belongs to a different address book. The handler answers it
// with a 404, like the calendar share routes (ErrCalendarShareNotFound).
var ErrAddressBookShareNotFound = errors.New("share not found")

// ErrInvalidAddressBookShare marks a request the caller can correct (unknown
// user, self-share, invalid permission, already shared).
var ErrInvalidAddressBookShare = errors.New("invalid address book share request")

// invalidShareError is an ErrInvalidAddressBookShare whose text is exactly the
// message for the caller.
type invalidShareError string

func (e invalidShareError) Error() string { return string(e) }
func (e invalidShareError) Unwrap() error { return ErrInvalidAddressBookShare }

func invalidSharef(format string, a ...any) error {
	return invalidShareError(fmt.Sprintf(format, a...))
}

// ownedAddressBook loads the address book a share request names. Missing and
// not owned are the same addressbook.ErrNotFound.
func ownedAddressBook(ctx context.Context, repo addressbook.Repository, userID, addressBookID uint) (*addressbook.AddressBook, error) {
	ab, err := repo.GetByID(ctx, addressBookID)
	if err != nil {
		return nil, fmt.Errorf("failed to load address book: %w", err)
	}
	if ab == nil || ab.UserID != userID {
		return nil, addressbookuc.ErrNotFound
	}
	return ab, nil
}

// loadAddressBookShare loads the share a request names within an address book
// whose ownership the caller has checked.
func loadAddressBookShare(ctx context.Context, repo sharing.AddressBookShareRepository, addressBookID uint, shareUUID string) (*sharing.AddressBookShare, error) {
	// The repository answers (nil, nil) for an unknown id; an error is a
	// storage failure, not a missing share.
	share, err := repo.GetByUUID(ctx, shareUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to load share: %w", err)
	}
	if share == nil || share.AddressBookID != addressBookID {
		return nil, ErrAddressBookShareNotFound
	}
	return share, nil
}
