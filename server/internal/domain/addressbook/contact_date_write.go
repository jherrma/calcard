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

// removeDatesExcept deletes every date property of card — BDAY, ANNIVERSARY
// and X-ABDATE — that is not in keep, together with the X-ABLabel of a group
// that held nothing but removed dates.
func removeDatesExcept(card vcard.Card, keep map[*vcard.Field]bool) {
	removeFieldsExcept(card, keep, vcard.FieldBirthday, vcard.FieldAnniversary, FieldAppleDate)
}

// SetBirthday makes value the card's only BDAY, or removes the birthday when
// value is empty. Every stored BDAY goes, grouped ones included, with its
// parameters (an X-APPLE-OMIT-YEAR describes the old value only) and with the
// X-ABLabel of a group that held nothing else. reminder, when not empty, is the
// new date's own reminder: a caller that moves the birthday passes the one the
// contact had (BirthdayOf), so it fires for the new date.
func SetBirthday(card vcard.Card, value, reminder string) {
	removeFieldsExcept(card, nil, vcard.FieldBirthday)
	if value == "" {
		return
	}
	params := make(vcard.Params)
	if reminder != "" {
		params.Set(ParamReminder, reminder)
	}
	card.Set(vcard.FieldBirthday, &vcard.Field{Value: value, Params: params})
}

// removeFieldsExcept deletes the named properties of card that are not in keep,
// together with the X-ABLabel of a group that held nothing but removed ones.
func removeFieldsExcept(card vcard.Card, keep map[*vcard.Field]bool, names ...string) {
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
	// A group that still holds another property (other than its label) keeps
	// its label.
	for name, fields := range card {
		if name == FieldAppleLabel {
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

// WriteContactDates makes dates the dates of card. A date the card already
// holds (SameDate) keeps its property and label untouched, so writing back what
// ParseContactDates returned changes no date line; every other date property is
// removed, also one that does not parse, and every other date is added: the
// birthday (the first one) becomes BDAY; an anniversary
// becomes ANNIVERSARY in vCard 4.0 and Apple's labelled X-ABDATE in 3.0 (Apple
// Contacts reads no ANNIVERSARY there); any other date becomes a grouped
// itemN.X-ABDATE with itemN.X-ABLabel. A date that is not yearly carries
// X-CALCARD-YEARLY=FALSE, a date with its own reminder X-CALCARD-REMINDER.
// ParseContactDates reads back exactly these dates.
func WriteContactDates(card vcard.Card, dates []ContactDate) {
	stored := storedDates(card)
	keep := map[*vcard.Field]bool{}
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
	removeDatesExcept(card, keep)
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
