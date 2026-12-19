package database

import (
	"github.com/jherrma/caldav-server/internal/domain/addressbook"

	"github.com/jherrma/caldav-server/internal/domain"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
)

// Models returns all domain models for migration
func Models() []interface{} {
	return []interface{}{
		&user.User{},
		&user.EmailVerification{},
		&user.RefreshToken{},
		&user.PasswordReset{},
		&user.AppPassword{},
		&user.OAuthConnection{},
		&user.UserPreference{},
		&domain.SystemSetting{},
		&calendar.Calendar{},
		&calendar.CalendarObject{},
		&calendar.SyncChangeLog{},
		&calendar.CalendarSubscription{},
		&calendar.AlarmAcknowledgement{},
		&addressbook.AddressBook{},
		&addressbook.AddressObject{},
		&addressbook.ContactPhoto{},
		&addressbook.ContactDate{},
		&addressbook.SyncChangeLog{},
		&user.CalDAVCredential{},
		&user.CardDAVCredential{},
		&user.MCPToken{},
		&sharing.CalendarShare{},
		&sharing.AddressBookShare{},
	}
}
