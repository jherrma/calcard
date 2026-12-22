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
		Birthday:      card.PreferredValue(vcard.FieldBirthday),
		Notes:         card.PreferredValue(vcard.FieldNote),
	}

	// Dates (#254): the birthday, anniversaries and labelled dates.
	c.Dates = FromDomainDates(addressbook.ParseContactDates(card))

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

	// Photo (base64)
	if field := card.Get(vcard.FieldPhoto); field != nil {
		c.Photo = field.Value
		c.PhotoType = extractType(field.Params)
	}

	return c, nil
}

// managedVCardFields are the properties applyContactToCard clears and writes
// again. BDAY is not among them: it is written only when it changed (#254).
// PatchVCard clears these before re-writing them, so a web-UI edit refreshes
// the managed values while leaving every other property (CATEGORIES, X-*,
// IMPP, grouped props, …) untouched. VERSION and UID are deliberately NOT
// listed: VERSION is set only when absent and UID only when the contact
// carries one, so an existing card's identity is never clobbered.
var managedVCardFields = []string{
	vcard.FieldFormattedName,
	vcard.FieldName,
	vcard.FieldNickname,
	vcard.FieldOrganization,
	vcard.FieldTitle,
	vcard.FieldNote,
	vcard.FieldEmail,
	vcard.FieldTelephone,
	vcard.FieldAddress,
	vcard.FieldURL,
	vcard.FieldPhoto,
	vcard.FieldRevision,
}

// applyContactToCard writes the managed contact fields onto card, replacing any
// existing managed values but preserving unmanaged properties already present.
func applyContactToCard(card vcard.Card, c *contact.Contact) {
	// A dates list is the contact's whole set of dates (#254), written against
	// the stored ones so an unchanged date keeps its line. The Birthday field
	// still applies when the list has no birthday. Validated by the use cases.
	// Without a list, a birthday that is still the one ToContact read leaves
	// every BDAY line alone (group, parameters, further BDAYs); a changed one
	// keeps the reminder of the birthday it replaces.
	stored := addressbook.ParseContactDates(card)
	oldBirthday, _ := addressbook.BirthdayOf(stored)
	if c.Dates != nil {
		rows, _ := ToDomainDates(c.Dates, stored)
		addressbook.WriteContactDates(card, rows)
		if _, ok := addressbook.BirthdayOf(rows); !ok {
			addressbook.SetBirthday(card, c.Birthday, oldBirthday.Reminder)
		}
	} else if c.Birthday != card.PreferredValue(vcard.FieldBirthday) {
		addressbook.SetBirthday(card, c.Birthday, oldBirthday.Reminder)
	}

	// Clear the managed fields before re-writing them, but only the plain
	// (ungrouped) instances. Grouped entries such as item1.URL are part of an
	// Apple-style custom-label linkage (item1.URL + item1.X-ABLabel); deleting
	// them here would orphan the X-ABLabel, so they are left untouched.
	for _, f := range managedVCardFields {
		fields := card[f]
		if len(fields) == 0 {
			continue
		}
		grouped := fields[:0:0]
		for _, fld := range fields {
			if fld.Group != "" {
				grouped = append(grouped, fld)
			}
		}
		if len(grouped) > 0 {
			card[f] = grouped
		} else {
			delete(card, f)
		}
	}

	if card.Value(vcard.FieldVersion) == "" {
		card.SetValue(vcard.FieldVersion, "3.0")
	}
	if c.UID != "" {
		card.SetValue(vcard.FieldUID, c.UID)
	}
	card.SetValue(vcard.FieldFormattedName, c.FormattedName)

	// Name
	name := &vcard.Name{
		FamilyName:      c.FamilyName,
		GivenName:       c.GivenName,
		AdditionalName:  c.MiddleName,
		HonorificPrefix: c.Prefix,
		HonorificSuffix: c.Suffix,
	}
	card.SetName(name)

	if c.Nickname != "" {
		card.SetValue(vcard.FieldNickname, c.Nickname)
	}
	if c.Organization != "" {
		card.SetValue(vcard.FieldOrganization, c.Organization)
	}
	if c.Title != "" {
		card.SetValue(vcard.FieldTitle, c.Title)
	}
	if c.Notes != "" {
		card.SetValue(vcard.FieldNote, c.Notes)
	}

	// Emails
	for _, e := range c.Emails {
		params := make(vcard.Params)
		if e.Type != "" {
			params.Set(vcard.ParamType, e.Type)
		}
		if e.Primary {
			addTypeParam(params, "PREF")
		}
		card.Add(vcard.FieldEmail, &vcard.Field{Value: e.Value, Params: params})
	}

	// Phones
	for _, p := range c.Phones {
		params := make(vcard.Params)
		if p.Type != "" {
			params.Set(vcard.ParamType, p.Type)
		}
		if p.Primary {
			addTypeParam(params, "PREF")
		}
		card.Add(vcard.FieldTelephone, &vcard.Field{Value: p.Value, Params: params})
	}

	// Addresses
	for _, a := range c.Addresses {
		addr := &vcard.Address{
			StreetAddress: a.Street,
			Locality:      a.City,
			Region:        a.State,
			PostalCode:    a.PostalCode,
			Country:       a.Country,
		}

		// Create field and params manually to ensure we attach them correctly
		// Since card.AddAddress uses address.field() which might not have our params yet
		if addr.Field == nil {
			addr.Field = &vcard.Field{}
		}
		if addr.Field.Params == nil {
			addr.Field.Params = make(vcard.Params)
		}

		if a.Type != "" {
			addr.Field.Params.Set(vcard.ParamType, a.Type)
		}

		card.AddAddress(addr)
	}

	// URLs
	for _, u := range c.URLs {
		params := make(vcard.Params)
		if u.Type != "" {
			params.Set(vcard.ParamType, u.Type)
		}
		card.Add(vcard.FieldURL, &vcard.Field{Value: u.Value, Params: params})
	}

	// Photo
	if c.Photo != "" {
		params := make(vcard.Params)
		params.Set("ENCODING", "b")
		t := "JPEG"
		if c.PhotoType != "" {
			t = c.PhotoType
		}
		params.Set("TYPE", t)
		card.Add(vcard.FieldPhoto, &vcard.Field{Value: c.Photo, Params: params})
	}

	// A contact saved without a formatted name still needs an FN (RFC 6350
	// §6.2.1): derive it from the name, organization, … written above.
	addressbook.EnsureFormattedName(card)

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

// PatchVCard applies the managed fields of c onto an existing vCard blob,
// preserving every unmanaged property (CATEGORIES, X-*, IMPP, grouped props,
// custom params) that a web-UI edit would otherwise silently drop. Falls back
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

func addTypeParam(params vcard.Params, t string) {
	params.Add(vcard.ParamType, t)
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
