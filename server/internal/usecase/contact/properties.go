package contact

import (
	"cmp"
	"slices"
	"strings"

	"github.com/emersion/go-vcard"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/contact"
)

// listEntry is one e-mail, phone, address or URL as the API shows it: what an
// edit sends back and what a stored line is compared by.
type listEntry struct {
	value   string
	typ     string
	primary bool
}

func (e listEntry) equal(o listEntry) bool {
	return e.value == o.value && e.sameType(o) && e.primary == o.primary
}

func (e listEntry) sameType(o listEntry) bool { return strings.EqualFold(e.typ, o.typ) }

func emailEntries(emails []contact.Email) []listEntry {
	out := make([]listEntry, 0, len(emails))
	for _, e := range emails {
		out = append(out, listEntry{value: e.Value, typ: e.Type, primary: e.Primary})
	}
	return out
}

func phoneEntries(phones []contact.Phone) []listEntry {
	out := make([]listEntry, 0, len(phones))
	for _, p := range phones {
		out = append(out, listEntry{value: p.Value, typ: p.Type, primary: p.Primary})
	}
	return out
}

func urlEntries(urls []contact.URL) []listEntry {
	out := make([]listEntry, 0, len(urls))
	for _, u := range urls {
		out = append(out, listEntry{value: u.Value, typ: u.Type})
	}
	return out
}

// addressEntries renders each address as the five ADR components the API has:
// street;city;state;postal code;country.
func addressEntries(addresses []contact.Address) []listEntry {
	out := make([]listEntry, 0, len(addresses))
	for _, a := range addresses {
		out = append(out, listEntry{
			value: strings.Join([]string{a.Street, a.City, a.State, a.PostalCode, a.Country}, ";"),
			typ:   a.Type,
		})
	}
	return out
}

// writeList makes want the entries of the multi-value property name (#286).
// stored is what ToContact reads from the card's lines, one entry per line. The
// API has no id for an entry, so each wanted one is matched to a stored line:
//
//  1. the same entry: the line is left alone, group, X-ABLabel and parameters
//     included. When lines go, a grouped one is kept rather than its ungrouped
//     copy, so removing a duplicate made before #286 keeps the label;
//  2. the same value: the line gets the new type / primary flag;
//  3. the same type: the line gets the new value. Skipped when fewer entries of
//     that type are left over than lines, because then it is unknown which one
//     was edited, and a custom label must not move to another entry.
//
// Any other entry is added as a plain line. Every line without an entry is
// removed, with the label of its group.
func writeList(card vcard.Card, name string, stored, want []listEntry) {
	fields := card[name]
	lineOf := make([]int, len(want)) // index into fields, -1 = a new line
	taken := make([]bool, len(fields))
	for i := range lineOf {
		lineOf[i] = -1
	}
	order := make([]int, len(fields))
	for j := range order {
		order[j] = j
	}
	match := func(order []int, same func(stored, want listEntry) bool) {
		for i, w := range want {
			for _, j := range order {
				if lineOf[i] < 0 && !taken[j] && same(stored[j], w) {
					lineOf[i], taken[j] = j, true
				}
			}
		}
	}
	groupedFirst := slices.Clone(order)
	if len(want) < len(fields) {
		slices.SortStableFunc(groupedFirst, func(a, b int) int {
			return cmp.Compare(min(len(fields[b].Group), 1), min(len(fields[a].Group), 1))
		})
	}
	match(groupedFirst, listEntry.equal)
	match(order, func(s, w listEntry) bool { return s.value == w.value && s.sameType(w) })
	match(order, func(s, w listEntry) bool { return s.value == w.value })
	match(order, func(s, w listEntry) bool {
		if !s.sameType(w) {
			return false
		}
		surplus := 0
		for j := range stored {
			if !taken[j] && stored[j].sameType(w) {
				surplus++
			}
		}
		for i := range want {
			if lineOf[i] < 0 && want[i].sameType(w) {
				surplus--
			}
		}
		return surplus <= 0
	})

	keep := map[*vcard.Field]bool{}
	for _, j := range lineOf {
		if j >= 0 {
			keep[fields[j]] = true
		}
	}
	addressbook.RemoveFieldsExcept(card, keep, name)

	var result []*vcard.Field
	for i, w := range want {
		var f *vcard.Field
		var old listEntry
		if j := lineOf[i]; j >= 0 {
			f, old = fields[j], stored[j]
		} else {
			f = &vcard.Field{}
		}
		if f.Params == nil {
			f.Params = make(vcard.Params)
		}
		if w.value != old.value {
			setListValue(card, name, f, w.value)
		}
		if !w.sameType(old) {
			setType(f.Params, w.typ)
			// Clients show the custom label instead of the type, so it would
			// hide the type just picked.
			if w.typ != "" {
				addressbook.RemoveGroupLabel(card, f)
			}
		}
		if w.primary != old.primary {
			setPrimary(f.Params, w.primary)
		}
		result = append(result, f)
	}
	if len(result) > 0 {
		card[name] = result
	}
}

// setListValue writes a changed value, keeping what the API cannot show and the
// change does not touch.
func setListValue(card vcard.Card, name string, f *vcard.Field, value string) {
	if name == vcard.FieldAddress {
		// PO box and extended address (flat, floor) belong to the street.
		old := strings.Split(f.Value, ";")
		for len(old) < 7 {
			old = append(old, "")
		}
		street, _, _ := strings.Cut(value, ";")
		if old[2] != street {
			old[0], old[1] = "", ""
		}
		// Apple's X-ABADR is the country code of its group's address.
		if country := value[strings.LastIndex(value, ";")+1:]; old[6] != country {
			addressbook.RemoveGroupCountry(card, f)
		}
		value = old[0] + ";" + old[1] + ";" + value
	}
	setValue(f, value)
}

// setValue replaces a line's value and drops the parameters that describe the
// old value only (its encoding, formatted address, coordinates, sort key, …).
func setValue(f *vcard.Field, value string) {
	f.Value = value
	for _, p := range []string{vcard.ParamValue, "ENCODING", "LABEL", vcard.ParamGeolocation,
		vcard.ParamTimezone, vcard.ParamSortAs, "X-EVOLUTION-E164"} {
		delete(f.Params, p)
	}
}

// setType makes typ the line's type, keeping a TYPE=PREF marker.
func setType(params vcard.Params, typ string) {
	pref := params.HasType("PREF")
	delete(params, vcard.ParamType)
	if typ != "" {
		params.Set(vcard.ParamType, typ)
	}
	if pref && !params.HasType("PREF") {
		params.Add(vcard.ParamType, "PREF")
	}
}

// setPrimary marks the line as preferred, or removes every such mark
// (TYPE=PREF and vCard 4.0's PREF=n).
func setPrimary(params vcard.Params, primary bool) {
	if primary {
		if !params.HasType("PREF") {
			params.Add(vcard.ParamType, "PREF")
		}
		return
	}
	delete(params, vcard.ParamPreferred)
	var types []string
	for _, t := range params[vcard.ParamType] {
		if !strings.EqualFold(t, "PREF") {
			types = append(types, t)
		}
	}
	if len(types) == 0 {
		delete(params, vcard.ParamType)
	} else {
		params[vcard.ParamType] = types
	}
}

// writeSingle makes value what the API reads for a property it shows one value
// of (the preferred one). An unchanged value leaves every line alone, a changed
// one is written into the line it was read from, an empty one removes them all.
func writeSingle(card vcard.Card, name, value string) {
	switch f := card.Preferred(name); {
	case value == card.PreferredValue(name):
	case value == "":
		addressbook.RemoveFieldsExcept(card, nil, name)
	case f == nil:
		card.SetValue(name, value)
	default:
		setValue(f, value)
	}
}

// writeName is writeSingle for the structured N, which every card gets.
func writeName(card vcard.Card, c *contact.Contact) {
	value := strings.Join([]string{c.FamilyName, c.GivenName, c.MiddleName, c.Prefix, c.Suffix}, ";")
	if n := card.Name(); n == nil {
		card.SetValue(vcard.FieldName, value)
	} else if value != strings.Join([]string{n.FamilyName, n.GivenName, n.AdditionalName, n.HonorificPrefix, n.HonorificSuffix}, ";") {
		setValue(n.Field, value)
	}
}

// writePhoto replaces the card's photo unless it is the one ToContact read.
func writePhoto(card vcard.Card, data, photoType string) {
	if f := card.Get(vcard.FieldPhoto); f != nil && f.Value == data && extractType(f.Params) == photoType {
		return
	}
	addressbook.RemoveFieldsExcept(card, nil, vcard.FieldPhoto)
	if data == "" {
		return
	}
	if photoType == "" {
		photoType = "JPEG"
	}
	card.Set(vcard.FieldPhoto, &vcard.Field{Value: data, Params: vcard.Params{
		"ENCODING":      {"b"},
		vcard.ParamType: {photoType},
	}})
}
