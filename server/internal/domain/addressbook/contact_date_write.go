package addressbook

import (
	"fmt"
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

// isDateField reports whether name is one of the contact-date properties
// WriteContactDates replaces.
func isDateField(name string) bool {
	return name == vcard.FieldBirthday || name == vcard.FieldAnniversary || name == FieldAppleDate
}

// RemoveContactDates deletes every date property of card — BDAY, ANNIVERSARY
// and X-ABDATE — together with the X-ABLabel of a group that held nothing but
// a removed date.
func RemoveContactDates(card vcard.Card) {
	groups := map[string]bool{}
	for _, name := range []string{vcard.FieldBirthday, vcard.FieldAnniversary, FieldAppleDate} {
		for _, f := range card[name] {
			if f.Group != "" {
				groups[strings.ToLower(f.Group)] = true
			}
		}
		delete(card, name)
	}
	if len(groups) == 0 {
		return
	}
	// A group that still holds another property (other than its label) keeps
	// its label.
	for name, fields := range card {
		if name == FieldAppleLabel || isDateField(name) {
			continue
		}
		for _, f := range fields {
			delete(groups, strings.ToLower(f.Group))
		}
	}
	labels := card[FieldAppleLabel][:0:0]
	for _, l := range card[FieldAppleLabel] {
		if !groups[strings.ToLower(l.Group)] {
			labels = append(labels, l)
		}
	}
	if len(labels) == 0 {
		delete(card, FieldAppleLabel)
	} else {
		card[FieldAppleLabel] = labels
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

// WriteContactDates replaces every date property of card with dates. The
// birthday (label "Birthday", the first one) becomes BDAY; "Anniversary"
// becomes ANNIVERSARY in vCard 4.0 and Apple's labelled X-ABDATE in 3.0 (Apple
// Contacts reads no ANNIVERSARY there); any other label becomes a grouped
// itemN.X-ABDATE with itemN.X-ABLabel. A date that is not yearly carries
// X-CALCARD-YEARLY=FALSE, a date with its own reminder X-CALCARD-REMINDER.
// ParseContactDates reads back exactly these dates.
func WriteContactDates(card vcard.Card, dates []ContactDate) {
	RemoveContactDates(card)
	version := card.Value(vcard.FieldVersion)
	item := 0
	birthdayDone := false
	for _, d := range dates {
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
		case strings.EqualFold(label, LabelBirthday) && !birthdayDone:
			birthdayDone = true
			card.Add(vcard.FieldBirthday, &vcard.Field{Value: value, Params: params})
		case strings.EqualFold(label, LabelAnniversary) && version == "4.0":
			card.Add(vcard.FieldAnniversary, &vcard.Field{Value: value, Params: params})
		default:
			appleLabel := label
			switch {
			case strings.EqualFold(label, LabelAnniversary):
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
