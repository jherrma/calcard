package contact

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-vcard"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/contact"
)

// ToContact parses vCard data into a Contact struct
func ToContact(vcardData string) (*contact.Contact, error) {
	dec := vcard.NewDecoder(strings.NewReader(vcardData))
	card, err := dec.Decode()
	if err != nil {
		return nil, fmt.Errorf("failed to parse vcard: %w", err)
	}

	c := &contact.Contact{
		UID:           card.Value(vcard.FieldUID),
		FormattedName: card.PreferredValue(vcard.FieldFormattedName),
		Organization:  card.PreferredValue(vcard.FieldOrganization),
		Title:         card.PreferredValue(vcard.FieldTitle),
		Notes:         card.PreferredValue(vcard.FieldNote),
	}

	// Dates (#254): the birthday, anniversaries and labelled dates.
	dates := addressbook.ParseContactDates(card)
	c.Dates = FromDomainDates(dates)
	c.Birthday = birthdayValue(card, dates)

	// Name
	if n := card.Name(); n != nil {
		c.FamilyName = n.FamilyName
		c.GivenName = n.GivenName
		c.MiddleName = n.AdditionalName
		c.Prefix = n.HonorificPrefix
		c.Suffix = n.HonorificSuffix
	}

	// Nickname
	if nn := card.PreferredValue(vcard.FieldNickname); nn != "" {
		c.Nickname = nn
	}

	readLists(card, c)

	// Photo (base64)
	if field := card.Get(vcard.FieldPhoto); field != nil {
		c.Photo = field.Value
		c.PhotoType = extractType(field.Params)
	}

	return c, nil
}

// readLists reads the multi-value properties, one entry per line in card order;
// writeList relies on that to match entries to lines.
func readLists(card vcard.Card, c *contact.Contact) {
	// Emails
	for _, field := range card[vcard.FieldEmail] {
		c.Emails = append(c.Emails, contact.Email{
			Value:   field.Value,
			Type:    extractType(field.Params),
			Primary: isPrimary(field.Params),
		})
	}

	// Phones
	for _, field := range card[vcard.FieldTelephone] {
		c.Phones = append(c.Phones, contact.Phone{
			Value:   field.Value,
			Type:    extractType(field.Params),
			Primary: isPrimary(field.Params),
		})
	}

	// Addresses
	for _, addr := range card.Addresses() {
		// addr is *vcard.Address
		// Check for Params on the underlying field
		// vcard.Address embeds *Field
		c.Addresses = append(c.Addresses, contact.Address{
			Type:       extractType(addr.Field.Params),
			Street:     addr.StreetAddress,
			City:       addr.Locality,
			State:      addr.Region,
			PostalCode: addr.PostalCode,
			Country:    addr.Country,
		})
	}

	// URLs
	for _, field := range card[vcard.FieldURL] {
		c.URLs = append(c.URLs, contact.URL{
			Value: field.Value,
			Type:  extractType(field.Params),
		})
	}
}

// birthdayValue is the birthday field of a contact: the date of the birthday
// among its dates, so YYYY-MM-DD, or --MM-DD without a year and never the
// placeholder year a vCard may hold (1604, 0000) (#315). A BDAY that is no date
// is shown as it is stored.
func birthdayValue(card vcard.Card, dates []addressbook.ContactDate) string {
	if b, ok := addressbook.BirthdayOf(dates); ok {
		return b.DateString()
	}
	return card.PreferredValue(vcard.FieldBirthday)
}

// sameBirthday reports whether value, a birthday field sent by a client, is the
// birthday card has: the one birthdayValue shows or the same date written
// another way. That includes the vCard's own spelling (1604-12-24), which this
// field returned before #315, so a client may still send it back.
func sameBirthday(card vcard.Card, value string) bool {
	dates := addressbook.ParseContactDates(card)
	if value == birthdayValue(card, dates) {
		return true
	}
	stored, ok := addressbook.BirthdayOf(dates)
	if !ok {
		return false
	}
	m, d, y, ok := addressbook.ParseDateValue(value, "")
	sent := stored
	sent.Month, sent.Day, sent.Year = m, d, y
	return ok && stored.SameDate(sent)
}

// applyContactToCard writes the contact's fields onto card. Only what differs
// from what ToContact reads from the card is written: an unchanged field keeps
// its lines, grouped (Apple's item1.EMAIL + item1.X-ABLabel) or not, with every
// parameter (#286), and so do the properties the API does not know
// (CATEGORIES, X-*, IMPP, …). VERSION is set only when absent and UID only when
// the contact carries one, so an existing card's identity is never clobbered.
func applyContactToCard(card vcard.Card, c *contact.Contact) {
	// A dates list is the contact's whole set of dates (#254), written against
	// the stored ones so an unchanged date keeps its line. The Birthday field
	// still applies when the list has no birthday. Validated by the use cases.
	// Without a list, a birthday that is still the stored one (sameBirthday) leaves
	// every BDAY line alone (group, parameters, further BDAYs); a changed one
	// keeps the reminder of the birthday it replaces.
	stored := addressbook.ParseContactDates(card)
	oldBirthday, _ := addressbook.BirthdayOf(stored)
	if c.Dates != nil {
		rows, _ := ToDomainDates(c.Dates, stored)
		addressbook.WriteContactDates(card, rows)
		if _, ok := addressbook.BirthdayOf(rows); !ok && !sameBirthday(card, c.Birthday) {
			addressbook.SetBirthday(card, c.Birthday, oldBirthday.Reminder)
		}
	} else if !sameBirthday(card, c.Birthday) {
		addressbook.SetBirthday(card, c.Birthday, oldBirthday.Reminder)
	}

	// What the card's lines say now, one entry per line.
	var current contact.Contact
	readLists(card, &current)

	if card.Value(vcard.FieldVersion) == "" {
		card.SetValue(vcard.FieldVersion, "3.0")
	}
	if c.UID != "" {
		card.SetValue(vcard.FieldUID, c.UID)
	}
	writeSingle(card, vcard.FieldFormattedName, c.FormattedName)
	writeName(card, c)
	writeSingle(card, vcard.FieldNickname, c.Nickname)
	writeSingle(card, vcard.FieldOrganization, c.Organization)
	writeSingle(card, vcard.FieldTitle, c.Title)
	writeSingle(card, vcard.FieldNote, c.Notes)

	writeList(card, vcard.FieldEmail, emailEntries(current.Emails), emailEntries(c.Emails))
	writeList(card, vcard.FieldTelephone, phoneEntries(current.Phones), phoneEntries(c.Phones))
	writeList(card, vcard.FieldAddress, addressEntries(current.Addresses), addressEntries(c.Addresses))
	writeList(card, vcard.FieldURL, urlEntries(current.URLs), urlEntries(c.URLs))
	writePhoto(card, c.Photo, c.PhotoType)

	// A contact saved without a formatted name still needs an FN (RFC 6350
	// §6.2.1): derive it from the name, organization, … written above.
	if !addressbook.EnsureFormattedName(card) && card.Get(vcard.FieldFormattedName) == nil {
		card.SetValue(vcard.FieldFormattedName, "")
	}

	// Revision. The "Z" suffix promises UTC, so the clock must be UTC too — a
	// local wall clock here is a wrong instant, off by the server's offset (F04).
	card.SetValue(vcard.FieldRevision, time.Now().UTC().Format("20060102T150405Z"))
}

// ToVCard converts a Contact struct to a fresh vCard string (create path).
func ToVCard(c *contact.Contact) (string, error) {
	card := make(vcard.Card)
	applyContactToCard(card, c)
	return encodeCard(card)
}

// PatchVCard applies the fields of c onto an existing vCard blob, preserving
// everything the edit does not change (see applyContactToCard). Falls back
// to a fresh ToVCard when the existing data can't be decoded.
func PatchVCard(existingVCardData string, c *contact.Contact) (string, error) {
	card, err := vcard.NewDecoder(strings.NewReader(existingVCardData)).Decode()
	if err != nil {
		return ToVCard(c)
	}
	applyContactToCard(card, c)
	return encodeCard(card)
}

func encodeCard(card vcard.Card) (string, error) {
	var buf bytes.Buffer
	if err := vcard.NewEncoder(&buf).Encode(card); err != nil {
		return "", err
	}
	// go-vcard escapes commas in comma-list properties (CATEGORIES) on encode;
	// restore the raw list separators. Shared with the CardDAV GET serve path,
	// which round-trips through the same encoder. See addressbook.RestoreVCardCommaLists.
	return addressbook.RestoreVCardCommaLists(buf.String()), nil
}

// Helpers

func extractType(params vcard.Params) string {
	if params == nil {
		return ""
	}
	types := params.Types()
	if len(types) > 0 {
		return strings.ToUpper(types[0])
	}
	return ""
}

func isPrimary(params vcard.Params) bool {
	if params == nil {
		return false
	}
	return params.HasType("PREF") || params.Get("PREF") != ""
}

// FromAddressObject maps an AddressObject to a Contact by parsing the
// canonical vCard blob. This is the same conversion single-contact GET uses
// (see GetUseCase.Execute), so list and detail endpoints return identical
// data — no more drift between "what you see in the list" and "what you see
// on the detail page" caused by denormalized columns lagging behind the
// vCard.
//
// Parse failures fall back to what can be read from the denormalized
// columns so a broken vCard doesn't hide the row entirely from list views.
func FromAddressObject(obj *addressbook.AddressObject) *contact.Contact {
	if obj == nil {
		return nil
	}
	c, err := ToContact(obj.VCardData)
	if err != nil || c == nil {
		c = &contact.Contact{
			UID:           obj.UID,
			FormattedName: obj.FormattedName,
			GivenName:     obj.GivenName,
			FamilyName:    obj.FamilyName,
			Organization:  obj.Organization,
		}
		if obj.Email != "" {
			c.Emails = []contact.Email{{Value: obj.Email, Primary: true}}
		}
		if obj.Phone != "" {
			c.Phones = []contact.Phone{{Value: obj.Phone, Primary: true}}
		}
	}

	// Apply the object-level fields that aren't part of the vCard itself.
	c.ID = obj.UUID
	c.AddressBookID = fmt.Sprintf("%d", obj.AddressBookID)
	c.Etag = obj.ETag
	c.CreatedAt = obj.CreatedAt
	c.UpdatedAt = obj.UpdatedAt

	// Expose the photo via its own URL (loaded separately by the client) rather
	// than inlining the base64 blob. ToContact fills c.Photo from the hydrated
	// vCard PHOTO property, so a non-empty value is the "has photo" signal. The
	// URL matches the one built by the single-contact GET handler; keep it
	// relative so the web frontend can prepend its configured API base URL.
	// The address-book segment is the UUID (#52) — the canonical external id the
	// photo route now expects — so callers that expose photo_url must ensure the
	// AddressBook association is populated: ListObjects/SearchObjects preload it,
	// and MoveUseCase sets it explicitly from the book it already loaded.
	// A listing read with addressbook.WithPhotoPresenceOnly carries no PHOTO
	// in VCardData, only HasPhoto (#268).
	if c.Photo != "" || obj.HasPhoto {
		c.PhotoURL = fmt.Sprintf("/api/v1/addressbooks/%s/contacts/%s/photo", obj.AddressBook.UUID, obj.UUID)
		c.Photo = "" // Drop the base64 blob so list payloads stay small.
	}
	return c
}
