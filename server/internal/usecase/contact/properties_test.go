package contact

import (
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/domain/contact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// appleCard is a card as Apple Contacts writes it: grouped lines with custom
// labels, several TYPE values, an ADR with its X-ABADR country code.
const appleCard = "BEGIN:VCARD\r\nVERSION:3.0\r\n" +
	"ADR;TYPE=WORK;X-FOO=bar:PO 7;Floor 2;Main St 1;Town;ST;12345;Germany\r\n" +
	"item4.ADR;TYPE=HOME;TYPE=pref:;;Side St 2;Town;;12345;Germany\r\n" +
	"item1.EMAIL;TYPE=INTERNET;TYPE=pref:school@example.test\r\n" +
	"EMAIL;TYPE=INTERNET;TYPE=WORK;X-FOO=bar:work@example.test\r\n" +
	"FN;X-FOO=bar:Ada Lovelace\r\n" +
	"N;SORT-AS=Lovelace:Lovelace;Ada;;;\r\n" +
	"item5.NOTE:first\r\nNOTE;LANGUAGE=de:zweite\r\n" +
	"ORG;X-FOO=bar:ACME;R&D\r\n" +
	"PHOTO;VALUE=uri:https://example.test/a.jpg\r\n" +
	"item2.TEL:+1 555 1\r\n" +
	"TEL;TYPE=CELL;TYPE=VOICE:+1 555 2\r\n" +
	"UID:u\r\n" +
	"item3.URL:https://example.test\r\n" +
	"item4.X-ABADR:de\r\n" +
	"item1.X-ABLABEL:School\r\nitem2.X-ABLABEL:Boat\r\nitem3.X-ABLABEL:Blog\r\n" +
	"END:VCARD\r\n"

func patch(t *testing.T, stored string, edit func(*contact.Contact)) string {
	t.Helper()
	c, err := ToContact(stored)
	require.NoError(t, err)
	c.Dates = nil
	edit(c)
	patched, err := PatchVCard(stored, c)
	require.NoError(t, err)
	var lines []string
	for _, l := range strings.SplitAfter(patched, "\r\n") {
		if !strings.HasPrefix(l, "REV:") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "")
}

// TestPatchVCardWritesOnlyWhatChanged (#286): grouped entries used to be kept
// and added again ungrouped, one more copy per edit, and could not be removed;
// ungrouped ones lost their parameters. Each edit must change exactly the
// lines named here and leave every other line byte for byte.
func TestPatchVCardWritesOnlyWhatChanged(t *testing.T) {
	const schoolLabel = "item1.X-ABLABEL:School\r\n"
	for name, tc := range map[string]struct {
		edit    func(*contact.Contact)
		replace []string // old, new, old, new, …
	}{
		"nothing": {func(*contact.Contact) {}, nil},
		"title only": {
			func(c *contact.Contact) { c.Title = "Countess" },
			[]string{"UID:u\r\n", "TITLE:Countess\r\nUID:u\r\n"},
		},
		"value of a grouped entry": {
			func(c *contact.Contact) {
				c.Emails[0].Value = "new@example.test"
				c.Phones[0].Value = "+1 555 9"
				c.URLs[0].Value = "https://new.example.test"
			},
			[]string{"school@", "new@", "+1 555 1", "+1 555 9", "https://example.test\r\n", "https://new.example.test\r\n"},
		},
		"a picked type replaces the custom label": {
			func(c *contact.Contact) { c.Emails[0].Type = "home" },
			[]string{"item1.EMAIL;TYPE=INTERNET;TYPE=pref", "item1.EMAIL;TYPE=home;TYPE=PREF", schoolLabel, ""},
		},
		"another primary": {
			func(c *contact.Contact) { c.Emails[0].Primary, c.Emails[1].Primary = false, true },
			[]string{"INTERNET;TYPE=pref", "INTERNET", "TYPE=WORK;X-FOO=bar:work@", "TYPE=WORK;TYPE=PREF;X-FOO=bar:work@"},
		},
		"removed grouped entries take their label": {
			func(c *contact.Contact) { c.Emails, c.Phones, c.URLs = c.Emails[1:], c.Phones[1:], nil },
			[]string{
				"item1.EMAIL;TYPE=INTERNET;TYPE=pref:school@example.test\r\n", "", "item2.TEL:+1 555 1\r\n", "",
				"item3.URL:https://example.test\r\n", "", schoolLabel, "",
				"item2.X-ABLABEL:Boat\r\n", "", "item3.X-ABLABEL:Blog\r\n", "",
			},
		},
		"one of two of a type removed, the other changed: the label moves to neither": {
			func(c *contact.Contact) { c.Emails = []contact.Email{{Type: "INTERNET", Value: "other@example.test"}} },
			[]string{
				"item1.EMAIL;TYPE=INTERNET;TYPE=pref:school@example.test\r\n", "",
				"EMAIL;TYPE=INTERNET;TYPE=WORK;X-FOO=bar:work@example.test\r\n", "EMAIL;TYPE=INTERNET:other@example.test\r\n",
				schoolLabel, "",
			},
		},
		"address, same street": {
			func(c *contact.Contact) { c.Addresses[0].City = "City" },
			[]string{"Main St 1;Town", "Main St 1;City"},
		},
		"address, another street and country": {
			func(c *contact.Contact) {
				c.Addresses[0].Street = "New St 3"
				c.Addresses[1].Country = "France"
			},
			[]string{"PO 7;Floor 2;Main St 1", ";;New St 3", "Side St 2;Town;;12345;Germany", "Side St 2;Town;;12345;France", "item4.X-ABADR:de\r\n", ""},
		},
		"removed address takes its country code": {
			func(c *contact.Contact) { c.Addresses = c.Addresses[:1] },
			[]string{"item4.ADR;TYPE=HOME;TYPE=pref:;;Side St 2;Town;;12345;Germany\r\n", "", "item4.X-ABADR:de\r\n", ""},
		},
		"single-value properties": {
			func(c *contact.Contact) { c.Notes, c.Organization, c.GivenName, c.Photo = "", "Other", "Augusta", "" },
			[]string{
				"item5.NOTE:first\r\nNOTE;LANGUAGE=de:zweite\r\n", "", ":ACME;R&D", ":Other",
				"N;SORT-AS=Lovelace:Lovelace;Ada", "N:Lovelace;Augusta", "PHOTO;VALUE=uri:https://example.test/a.jpg\r\n", "",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			want := appleCard
			for i := 0; i < len(tc.replace); i += 2 {
				require.Equal(t, 1, strings.Count(want, tc.replace[i]), "%q must name one place", tc.replace[i])
				want = strings.Replace(want, tc.replace[i], tc.replace[i+1], 1)
			}
			assert.Equal(t, want, patch(t, appleCard, tc.edit))
		})
	}
}

// A card duplicated before #286 is cleaned by removing the copy: the grouped
// line and its label stay, wherever the copy stands.
func TestRemovingADuplicateKeepsTheGroupedLine(t *testing.T) {
	const plain, grouped = "EMAIL;TYPE=HOME:a@example.test\r\n", "item1.EMAIL;TYPE=HOME;X-FOO=bar:a@example.test\r\n"
	card := func(lines string) string {
		return "BEGIN:VCARD\r\nVERSION:3.0\r\n" + lines + "FN:A\r\nN:A;;;;\r\nUID:u\r\nitem1.X-ABLABEL:School\r\nEND:VCARD\r\n"
	}
	assert.Equal(t, card(grouped), patch(t, card(plain+grouped), func(c *contact.Contact) { c.Emails = c.Emails[:1] }))
}
