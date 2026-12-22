package contact

import (
	"time"
)

// Contact represents a contact entity suitable for JSON serialization/deserialization
// and mapping to/from vCard data.
type Contact struct {
	ID            string `json:"id"`             // UUID of the AddressObject
	AddressBookID string `json:"addressbook_id"` // UUID of the AddressBook
	UID           string `json:"uid"`            // vCard UID
	Etag          string `json:"etag,omitempty"`

	// Name components
	Prefix        string `json:"prefix,omitempty"`
	GivenName     string `json:"given_name,omitempty"`
	MiddleName    string `json:"middle_name,omitempty"`
	FamilyName    string `json:"family_name,omitempty"`
	Suffix        string `json:"suffix,omitempty"`
	Nickname      string `json:"nickname,omitempty"`
	FormattedName string `json:"formatted_name,omitempty"`

	// Organization
	Organization string `json:"organization,omitempty"`
	Title        string `json:"title,omitempty"`

	// Lists
	Emails    []Email   `json:"emails,omitempty"`
	Phones    []Phone   `json:"phones,omitempty"`
	Addresses []Address `json:"addresses,omitempty"`
	URLs      []URL     `json:"urls,omitempty"`

	// Dates (#254) is every date of the contact, the birthday included
	// (kind "birthday"), in the order the vCard holds them. On a write, a non-nil
	// Dates replaces every date of the contact; a birthday entry in it wins
	// over the Birthday field. Nil leaves the dates other than the birthday
	// untouched.
	Dates []ContactDate `json:"dates,omitempty"`

	// Other
	// Birthday is YYYY-MM-DD, or --MM-DD without a year, as in Dates; a stored
	// BDAY that is no date is given as it is. Input also takes the other forms of
	// addressbook.ParseDateValue.
	Birthday  string `json:"birthday,omitempty"`
	Notes     string `json:"notes,omitempty"`
	Photo     string `json:"-"`                   // Internal storage for base64 photo data. Not exported in JSON list/get usually (served via URL)
	PhotoType string `json:"-"`                   // e.g. "JPEG", "PNG"
	PhotoURL  string `json:"photo_url,omitempty"` // Constructed URL for the photo

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Email struct {
	Type    string `json:"type"`
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
}

type Phone struct {
	Type    string `json:"type"`
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
}

type Address struct {
	Type       string `json:"type"`
	Street     string `json:"street,omitempty"`
	City       string `json:"city,omitempty"`
	State      string `json:"state,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	Country    string `json:"country,omitempty"`
}

type URL struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// ContactDate is one date of a contact (#254) as the REST API shows and
// takes it.
type ContactDate struct {
	// Label is "Birthday", "Anniversary", "Other" or the user's own text.
	Label string `json:"label"`
	// Date is YYYY-MM-DD, or --MM-DD for a date without a year.
	Date string `json:"date"`
	// Kind is "birthday" (at most one of the dates), "anniversary" or "other".
	// Always present in an answer; absent on input, the label "Birthday" or
	// "Anniversary" (any case) names the kind and any other label is "other".
	Kind string `json:"kind,omitempty"`
	// Yearly is whether the date recurs every year. Always present in an
	// answer; absent on input means yearly. The birthday and a date without a
	// year are always yearly: false is ignored there.
	Yearly *bool `json:"yearly,omitempty"`
	// Reminder is the date's own reminder ("none", "same_day_0900",
	// "same_day_0600", "day_before_0900"), or null for the user's default.
	Reminder *string `json:"reminder"`
}
