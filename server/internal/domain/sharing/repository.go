package sharing

import (
	"context"
)

// CalendarShareRepository defines the interface for calendar share persistence
type CalendarShareRepository interface {
	Create(ctx context.Context, share *CalendarShare) error
	GetByUUID(ctx context.Context, uuid string) (*CalendarShare, error)
	ListByCalendarID(ctx context.Context, calendarID uint) ([]CalendarShare, error)
	FindCalendarsSharedWithUser(ctx context.Context, userID uint) ([]CalendarShare, error)
	// FindCalendarShareForUser returns the share of a live calendar with userID
	// whose calendar UUID or (legacy) path is segment, with Calendar and
	// Calendar.Owner loaded, or nil when there is none: the lowest share id
	// wins, the order FindCalendarsSharedWithUser lists them in. One indexed
	// join instead of every share of the user (#268).
	FindCalendarShareForUser(ctx context.Context, userID uint, segment string) (*CalendarShare, error)
	Update(ctx context.Context, share *CalendarShare) error
	Revoke(ctx context.Context, id uint) error
	GetByCalendarAndUser(ctx context.Context, calendarID, userID uint) (*CalendarShare, error)
	// There is no "delete every share of a calendar": calendar.CalendarRepository
	// .Delete removes them in the same transaction as the calendar itself.
}

// AddressBookShareRepository defines the interface for address book share persistence
type AddressBookShareRepository interface {
	Create(ctx context.Context, share *AddressBookShare) error
	GetByUUID(ctx context.Context, uuid string) (*AddressBookShare, error)
	ListByAddressBookID(ctx context.Context, addressBookID uint) ([]AddressBookShare, error)
	FindAddressBooksSharedWithUser(ctx context.Context, userID uint) ([]AddressBookShare, error)
	// FindAddressBookShareForUser is FindCalendarShareForUser for address
	// books: AddressBook and AddressBook.User loaded, nil when there is none.
	FindAddressBookShareForUser(ctx context.Context, userID uint, segment string) (*AddressBookShare, error)
	Update(ctx context.Context, share *AddressBookShare) error
	Revoke(ctx context.Context, id uint) error
	GetByAddressBookAndUser(ctx context.Context, addressBookID, userID uint) (*AddressBookShare, error)
	// There is no "delete every share of an address book":
	// addressbook.Repository.Delete removes them in the same transaction as the
	// book itself.
}
