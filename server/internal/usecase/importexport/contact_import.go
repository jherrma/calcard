package importexport

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/emersion/go-vcard"
	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
)

// ContactImportUseCase handles contact import from vCard format
type ContactImportUseCase struct {
	addressBookRepo addressbook.Repository
}

// NewContactImportUseCase creates a new contact import use case
func NewContactImportUseCase(addressBookRepo addressbook.Repository) *ContactImportUseCase {
	return &ContactImportUseCase{addressBookRepo: addressBookRepo}
}

// Execute imports contacts from vCard data
func (uc *ContactImportUseCase) Execute(ctx context.Context, userID uint, addressBookID uint, data []byte, opts ImportOptions) (*ImportResult, error) {
	// Verify WRITE access to the target book. Permission-based rather than
	// owner-only (#53) so importing a .vcf into a read-write shared book works —
	// otherwise a sharee could add contacts one at a time but not in bulk, which
	// is the same capability with a different button.
	perm, err := uc.addressBookRepo.GetUserPermission(ctx, addressBookID, userID)
	if err != nil {
		return nil, fmt.Errorf("address book not found")
	}
	if !perm.CanWrite() {
		return nil, fmt.Errorf("access denied")
	}

	ab, err := uc.addressBookRepo.GetByID(ctx, addressBookID)
	if err != nil || ab == nil {
		return nil, fmt.Errorf("address book not found")
	}

	// Default options
	if opts.DuplicateHandling == "" {
		opts.DuplicateHandling = "skip"
	}

	// Split vCard data into individual cards
	vcards := splitVCards(string(data))

	result := &ImportResult{
		Total: len(vcards),
	}

	// The book's contacts, read ONCE (identity columns only) and indexed by
	// vCard UID and path, instead of a UID and a path lookup per card (#268).
	// The index is kept as if every planned write had happened; contacts are
	// stored in batches (contactImportBatch).
	keys, err := uc.addressBookRepo.ListObjectKeys(ctx, addressBookID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch contacts: %w", err)
	}
	batch := &contactImportBatch{uc: uc, ctx: ctx, addressBookID: addressBookID, result: result,
		byUID: make(map[string]*addressbook.AddressObject, len(keys)), paths: make(map[string]bool, len(keys))}
	for i := range keys {
		if _, seen := batch.byUID[keys[i].UID]; !seen {
			batch.byUID[keys[i].UID] = &keys[i]
		}
		batch.paths[keys[i].Path] = true
	}

	for i, vcardData := range vcards {
		vcardData = strings.TrimSpace(vcardData)
		if vcardData == "" {
			continue
		}

		// Ensure CRLF line endings
		vcardData = normalizeLineEndings(vcardData)

		// A card a CardDAV client cannot read must not be stored: it is
		// served as-is later, and a missing VERSION even turns its DAV GET
		// into a 500.
		card, err := parseImportCard(vcardData)
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, ImportError{
				Index:   i,
				UID:     extractVCardUID(vcardData),
				Summary: extractVCardFN(vcardData),
				Error:   err.Error(),
			})
			continue
		}

		// Extract UID
		uid := card.Value(vcard.FieldUID)
		if uid == "" {
			// Generate a UID if missing
			uid = uuid.New().String()
			card.SetValue(vcard.FieldUID, uid)
		}

		// FN for error reporting (parseImportCard made sure there is one)
		fn := card.PreferredValue(vcard.FieldFormattedName)

		// Check for an existing contact with the same vCard UID in this book.
		// Look up by vCard UID (GetObjectByUID), not the internal DB UUID —
		// they are different identifiers, so the old GetObjectByUUID(uid) never
		// matched and every re-import duplicated.
		existing := batch.existing(uid)
		// A replaced contact keeps its path, so CardDAV clients see an update.
		preferredPath := ""
		var replace *addressbook.AddressObject

		if existing != nil {
			switch opts.DuplicateHandling {
			case "skip":
				result.Skipped++
				continue
			case "replace":
				// Deleted (by its internal UUID, not the vCard UID) together
				// with the create of its replacement.
				replace = existing
				delete(batch.byUID, uid)
				delete(batch.paths, existing.Path)
				preferredPath = existing.Path
			case "duplicate":
				// Generate new UID
				uid = uuid.New().String()
				card.SetValue(vcard.FieldUID, uid)
			}
		}

		// Store the card the way the REST and CardDAV write paths do: as the
		// go-vcard encoding of the parsed card.
		vcardData, err = encodeImportCard(card)
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, ImportError{
				Index:   i,
				UID:     uid,
				Summary: fn,
				Error:   fmt.Sprintf("invalid vCard: %v", err),
			})
			batch.keep(replace)
			continue
		}

		// Create address object. The internal DB UUID must be unique and
		// non-empty (the column has a unique index and NOT NULL) — otherwise
		// the second row in a multi-contact import collides on uuid="".
		obj := &addressbook.AddressObject{
			UUID:          uuid.New().String(),
			AddressBookID: addressBookID,
			UID:           uid,
			Path:          importObjectPath(uid, ".vcf", preferredPath, func(p string) bool { return batch.paths[p] }),
			ETag:          addressbook.NewETag(),
			VCardData:     vcardData,
			VCardVersion:  card.Value(vcard.FieldVersion),
			ContentLength: len(vcardData),
		}
		addressbook.ExtractDenormFieldsFromCard(card, obj)

		batch.add(addressbook.ImportWrite{Replace: replace, Create: obj}, ImportError{Index: i, UID: uid, Summary: fn})
	}
	batch.flush()
	if batch.birthdays {
		uc.addressBookRepo.RebuildBirthdays(ctx, addressBookID)
	}
	sortImportErrors(result)

	// ApplyImport advanced the address book's sync_token/ctag (and wrote the
	// change-log rows) inside its transactions. Do NOT re-Save the stale `ab`
	// struct here — that would clobber those tokens and desync the change log
	// from the address book row.

	return result, nil
}

// contactImportBatch is calendarImportBatch for contacts: writes stored in
// transactions of importBatchSize through ApplyImport (#268, finding 7), a
// failed batch retried contact by contact with DeleteObjectByUUID and
// CreateObject so the result names each failure as before.
type contactImportBatch struct {
	uc            *ContactImportUseCase
	ctx           context.Context
	addressBookID uint
	result        *ImportResult
	byUID         map[string]*addressbook.AddressObject
	paths         map[string]bool
	birthdays     bool // a stored batch changed birthdays

	writes []addressbook.ImportWrite
	items  []ImportError
}

// existing returns the indexed contact with uid, storing the pending batch
// first when that contact is in it.
func (b *contactImportBatch) existing(uid string) *addressbook.AddressObject {
	if obj := b.byUID[uid]; obj != nil && obj.ID == 0 {
		b.flush()
	}
	return b.byUID[uid]
}

// keep puts back a contact whose replacement could not be encoded: it stays
// in the book. (Before #268 it was deleted first and lost.)
func (b *contactImportBatch) keep(obj *addressbook.AddressObject) {
	if obj != nil {
		b.byUID[obj.UID] = obj
		b.paths[obj.Path] = true
	}
}

func (b *contactImportBatch) add(w addressbook.ImportWrite, item ImportError) {
	b.writes = append(b.writes, w)
	b.items = append(b.items, item)
	b.byUID[w.Create.UID] = w.Create
	b.paths[w.Create.Path] = true
	if len(b.writes) >= importBatchSize {
		b.flush()
	}
}

func (b *contactImportBatch) flush() {
	if len(b.writes) == 0 {
		return
	}
	writes, items := b.writes, b.items
	b.writes, b.items = nil, nil
	if birthdays, err := b.uc.addressBookRepo.ApplyImport(b.ctx, b.addressBookID, writes); err == nil {
		b.birthdays = b.birthdays || birthdays
		b.result.Imported += len(writes)
		return
	}
	repo := b.uc.addressBookRepo
	for i, w := range writes {
		fail := func(msg string) {
			b.result.Failed++
			item := items[i]
			item.Error = msg
			b.result.Errors = append(b.result.Errors, item)
			if b.byUID[w.Create.UID] == w.Create {
				delete(b.byUID, w.Create.UID)
			}
		}
		if w.Replace != nil {
			if err := repo.DeleteObjectByUUID(b.ctx, w.Replace.UUID); err != nil {
				fail(fmt.Sprintf("failed to delete existing: %v", err))
				b.keep(w.Replace)
				continue
			}
		}
		if err := repo.CreateObject(b.ctx, w.Create); err != nil {
			fail(fmt.Sprintf("failed to create: %v", err))
			continue
		}
		b.result.Imported++
	}
}

// splitVCards splits a vCard file containing multiple cards into individual cards
func splitVCards(data string) []string {
	var cards []string
	data = normalizeLineEndings(data)

	// Split by BEGIN:VCARD
	parts := strings.Split(data, "BEGIN:VCARD")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Re-add the BEGIN:VCARD
		cards = append(cards, "BEGIN:VCARD\r\n"+part)
	}

	return cards
}

// normalizeLineEndings converts all line endings to CRLF
func normalizeLineEndings(data string) string {
	// First normalize to LF, then convert to CRLF
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")
	data = strings.ReplaceAll(data, "\n", "\r\n")
	return data
}

// extractVCardUID extracts the UID from vCard data
func extractVCardUID(data string) string {
	for _, line := range strings.Split(data, "\r\n") {
		if strings.HasPrefix(strings.ToUpper(line), "UID:") {
			return line[len("UID:"):]
		}
	}
	return ""
}

// extractVCardFN extracts the FN (formatted name) from vCard data
func extractVCardFN(data string) string {
	for _, line := range strings.Split(data, "\r\n") {
		if strings.HasPrefix(strings.ToUpper(line), "FN:") {
			return line[len("FN:"):]
		}
	}
	return ""
}

// importVCardVersions are the vCard versions an import accepts: exactly the
// supported-address-data every CardDAV address book advertises (RFC 6352
// §6.2.2). A 2.1 card (QUOTED-PRINTABLE, bare TYPE values) would be served to
// clients that were promised 3.0 or 4.0.
var importVCardVersions = []string{"3.0", "4.0"}

// parseImportCard decodes one card of an import and checks what a CardDAV
// client needs to read it back: a VERSION it was promised (RFC 6350 §6.7.9)
// and an FN (RFC 6350 §6.2.1). A missing FN is derived from N, ORG, … rather
// than refused; only a card with nothing to derive it from fails. The error
// text is the reason reported in the import result.
func parseImportCard(data string) (vcard.Card, error) {
	card, err := vcard.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return nil, fmt.Errorf("invalid vCard: %v", err)
	}
	version := strings.TrimSpace(card.Value(vcard.FieldVersion))
	if version == "" {
		return nil, fmt.Errorf("invalid vCard: missing VERSION property")
	}
	if !slices.Contains(importVCardVersions, version) {
		return nil, fmt.Errorf("unsupported vCard version %q (3.0 and 4.0 are supported)", version)
	}
	card.SetValue(vcard.FieldVersion, version)
	if !addressbook.EnsureFormattedName(card) {
		return nil, fmt.Errorf("invalid vCard: no FN and no N, ORG, NICKNAME, EMAIL or TEL to derive one from")
	}
	return card, nil
}

// encodeImportCard serializes an imported card like the REST write path
// (contact.encodeCard): go-vcard's encoding with CATEGORIES list separators
// restored.
func encodeImportCard(card vcard.Card) (string, error) {
	var buf strings.Builder
	if err := vcard.NewEncoder(&buf).Encode(card); err != nil {
		return "", err
	}
	return addressbook.RestoreVCardCommaLists(buf.String()), nil
}

// Denormalized field derivation lives on AddressObject — see
// PopulateDenormFieldsFromVCard and ExtractDenormFieldsFromCard in
// domain/addressbook. All write paths funnel through those.
