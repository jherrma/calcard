package addressbook

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/emersion/go-vcard"
)

// appleAnniversaryLabel and appleOtherLabel are Apple's built-in X-ABLabel
// values for the two built-in date labels.
const (
	appleAnniversaryLabel = "_$!<Anniversary>!$_"
	appleOtherLabel       = "_$!<Other>!$_"
)

// SetBirthday makes value the card's only BDAY, or removes the birthday when
// value is empty. A date without a year is written in the form of the card's
// version (formatDateValue), any other value as it is. Every stored BDAY goes, grouped ones included, with its
// parameters (an X-APPLE-OMIT-YEAR describes the old value only) and with the
// X-ABLabel of a group that held nothing else. reminder, when not empty, is the
// new date's own reminder: a caller that moves the birthday passes the one the
// contact had (BirthdayOf), so it fires for the new date.
func SetBirthday(card vcard.Card, value, reminder string) {
	RemoveFieldsExcept(card, nil, vcard.FieldBirthday)
	if value == "" {
		return
	}
	params := make(vcard.Params)
	if m, d, year, ok := ParseDateValue(value, ""); ok && year == nil {
		value = formatDateValue(ContactDate{Month: m, Day: d}, card.Value(vcard.FieldVersion), params)
	}
	if reminder != "" {
		params.Set(ParamReminder, reminder)
	}
	card.Set(vcard.FieldBirthday, &vcard.Field{Value: value, Params: params})
}

// groupCompanions are the properties that only describe another one of their
// group: Apple's custom label and an address's country code.
var groupCompanions = []string{FieldAppleLabel, FieldAppleCountry}

// RemoveFieldsExcept deletes the named properties of card that are not in keep,
// together with the X-ABLabel and X-ABADR of a group that held nothing but
// removed ones.
func RemoveFieldsExcept(card vcard.Card, keep map[*vcard.Field]bool, names ...string) {
	groups := map[string]bool{}
	for _, name := range names {
		var kept []*vcard.Field
		for _, f := range card[name] {
			if keep[f] {
				kept = append(kept, f)
			} else if f.Group != "" {
				groups[strings.ToLower(f.Group)] = true
			}
		}
		if len(kept) == 0 {
			delete(card, name)
		} else {
			card[name] = kept
		}
	}
	if len(groups) == 0 {
		return
	}
	// A group that still holds another property keeps its label.
	for name, fields := range card {
		if slices.Contains(groupCompanions, name) {
			continue
		}
		for _, f := range fields {
			delete(groups, strings.ToLower(f.Group))
		}
	}
	for _, name := range groupCompanions {
		removeOfGroups(card, name, groups)
	}
}

// removeOfGroups deletes the property name from the given (lower-case) groups.
func removeOfGroups(card vcard.Card, name string, groups map[string]bool) {
	var kept []*vcard.Field
	for _, f := range card[name] {
		if !groups[strings.ToLower(f.Group)] {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		delete(card, name)
	} else {
		card[name] = kept
	}
}

// RemoveGroupLabel deletes the X-ABLabel of the line f, unless another property
// shares the group.
func RemoveGroupLabel(card vcard.Card, f *vcard.Field) {
	if f.Group == "" {
		return
	}
	for other, fields := range card {
		if slices.Contains(groupCompanions, other) {
			continue
		}
		for _, o := range fields {
			if o != f && strings.EqualFold(o.Group, f.Group) {
				return
			}
		}
	}
	removeOfGroups(card, FieldAppleLabel, map[string]bool{strings.ToLower(f.Group): true})
}

// RemoveGroupCountry deletes the X-ABADR country code of the address f.
func RemoveGroupCountry(card vcard.Card, f *vcard.Field) {
	if f.Group != "" {
		removeOfGroups(card, FieldAppleCountry, map[string]bool{strings.ToLower(f.Group): true})
	}
}

// nextItemGroup returns an "itemN" group name no property of card uses.
func nextItemGroup(card vcard.Card, n *int) string {
	used := map[string]bool{}
	for _, fields := range card {
		for _, f := range fields {
			if f.Group != "" {
				used[strings.ToLower(f.Group)] = true
			}
		}
	}
	for {
		*n++
		g := "item" + strconv.Itoa(*n)
		if !used[g] {
			return g
		}
	}
}

// formatDateValue renders a date as written to the vCard: YYYY-MM-DD with a
// year (what the API's birthday field has always written), and without one
// --MMDD in vCard 4.0 or Apple's 1604-MM-DD with X-APPLE-OMIT-YEAR=1604 in 3.0.
func formatDateValue(d ContactDate, version string, params vcard.Params) string {
	if d.Year != nil {
		return fmt.Sprintf("%04d-%02d-%02d", *d.Year, d.Month, d.Day)
	}
	if version == "4.0" {
		return fmt.Sprintf("--%02d%02d", d.Month, d.Day)
	}
	params.Set(ParamAppleOmitYear, "1604")
	return fmt.Sprintf("1604-%02d-%02d", d.Month, d.Day)
}

// WriteContactDates makes dates the dates of card. A date the card already
// holds (SameDate) keeps its property and label untouched, so writing back what
// ParseContactDates returned changes no date line; every other date it returned
// is removed, and every other date of the list is added: the
// birthday (the first one) becomes BDAY; an anniversary
// becomes ANNIVERSARY in vCard 4.0 and Apple's labelled X-ABDATE in 3.0 (Apple
// Contacts reads no ANNIVERSARY there); any other date becomes a grouped
// itemN.X-ABDATE with itemN.X-ABLabel. A date that is not yearly carries
// X-CALCARD-YEARLY=FALSE, a date with its own reminder X-CALCARD-REMINDER.
// ParseContactDates reads back exactly these dates.
//
// A date line that does not parse was never listed, so its absence from dates
// says nothing: it stays (#274). For the birthday that means the BDAY lines go
// only when dates bring another birthday or leave out the one that was listed.
func WriteContactDates(card vcard.Card, dates []ContactDate) {
	stored := storedDates(card)
	listed := map[*vcard.Field]bool{}
	birthdayListed := false
	for _, s := range stored {
		listed[s.field] = true
		birthdayListed = birthdayListed || s.row.IsBirthday()
	}
	keep := map[*vcard.Field]bool{}
	for _, name := range []string{vcard.FieldAnniversary, FieldAppleDate} {
		for _, f := range card[name] {
			if !listed[f] {
				keep[f] = true
			}
		}
	}
	birthdayDone := false
	var added []ContactDate
next:
	for _, d := range dates {
		for _, s := range stored {
			if !keep[s.field] && s.row.SameDate(d) {
				keep[s.field] = true
				birthdayDone = birthdayDone || d.IsBirthday()
				continue next
			}
		}
		added = append(added, d)
	}
	if birthdayDone || (!birthdayListed && !slices.ContainsFunc(added, ContactDate.IsBirthday)) {
		for _, f := range card[vcard.FieldBirthday] {
			keep[f] = true
		}
	}
	RemoveFieldsExcept(card, keep, vcard.FieldBirthday, vcard.FieldAnniversary, FieldAppleDate)
	version := card.Value(vcard.FieldVersion)
	item := 0
	for _, d := range added {
		params := make(vcard.Params)
		value := formatDateValue(d, version, params)
		if !d.Yearly && d.Year != nil {
			params.Set(ParamYearly, "FALSE")
		}
		if d.Reminder != "" {
			params.Set(ParamReminder, d.Reminder)
		}
		label := strings.TrimSpace(d.Label)
		switch {
		case d.IsBirthday() && !birthdayDone:
			birthdayDone = true
			card.Add(vcard.FieldBirthday, &vcard.Field{Value: value, Params: params})
		case d.Kind == KindAnniversary && version == "4.0":
			card.Add(vcard.FieldAnniversary, &vcard.Field{Value: value, Params: params})
		default:
			appleLabel := label
			switch {
			case d.Kind == KindAnniversary:
				appleLabel = appleAnniversaryLabel
			case strings.EqualFold(label, LabelOther):
				appleLabel = appleOtherLabel
			}
			group := nextItemGroup(card, &item)
			card.Add(FieldAppleDate, &vcard.Field{Value: value, Params: params, Group: group})
			card.Add(FieldAppleLabel, &vcard.Field{Value: appleLabel, Group: group})
		}
	}
}
