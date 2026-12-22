package contact

import (
	"context"
	"fmt"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/contact"
)

type UpdateUseCase struct {
	repo addressbook.Repository
}

func NewUpdateUseCase(repo addressbook.Repository) *UpdateUseCase {
	return &UpdateUseCase{repo: repo}
}

// UpdateInput defines fields that can be updated. Pointers indicate presence/value.
type UpdateInput struct {
	Prefix        *string            `json:"prefix"`
	GivenName     *string            `json:"given_name"`
	MiddleName    *string            `json:"middle_name"`
	FamilyName    *string            `json:"family_name"`
	Suffix        *string            `json:"suffix"`
	Nickname      *string            `json:"nickname"`
	FormattedName *string            `json:"formatted_name"`
	Organization  *string            `json:"organization"`
	Title         *string            `json:"title"`
	Emails        *[]contact.Email   `json:"emails"`
	Phones        *[]contact.Phone   `json:"phones"`
	Addresses     *[]contact.Address `json:"addresses"`
	URLs          *[]contact.URL     `json:"urls"`
	Birthday      *string            `json:"birthday"`
	Notes         *string            `json:"notes"`
	// Dates (#254), when present, replaces every date of the contact, the
	// birthday included (a Birthday entry wins over Birthday).
	Dates *[]contact.ContactDate `json:"dates"`
}

func (uc *UpdateUseCase) Execute(ctx context.Context, addressBookID uint, contactUUID string, input UpdateInput) (*contact.Contact, error) {
	// 1. Get existing object
	obj, err := uc.repo.GetObjectByUUID(ctx, contactUUID)
	if err != nil {
		return nil, err
	}
	if obj == nil || obj.AddressBookID != addressBookID {
		return nil, nil // Not found
	}
	// Validated against the stored dates: one sent back as it was read is
	// never refused (#254).
	stored := addressbook.ParseContactDatesFromVCard(obj.VCardData)
	if input.Dates != nil {
		if _, err := ToDomainDates(*input.Dates, stored); err != nil {
			return nil, err
		}
	}

	// 2. Parse current vCard
	currentContact, err := ToContact(obj.VCardData)
	if err != nil {
		return nil, fmt.Errorf("failed to parse existing vcard: %w", err)
	}

	// 3. Apply updates
	if input.FormattedName != nil {
		currentContact.FormattedName = *input.FormattedName
	}
	if input.FamilyName != nil {
		currentContact.FamilyName = *input.FamilyName
	}
	if input.GivenName != nil {
		currentContact.GivenName = *input.GivenName
	}
	if input.MiddleName != nil {
		currentContact.MiddleName = *input.MiddleName
	}
	if input.Prefix != nil {
		currentContact.Prefix = *input.Prefix
	}
	if input.Suffix != nil {
		currentContact.Suffix = *input.Suffix
	}
	if input.Nickname != nil {
		currentContact.Nickname = *input.Nickname
	}
	if input.Organization != nil {
		currentContact.Organization = *input.Organization
	}
	if input.Title != nil {
		currentContact.Title = *input.Title
	}
	if input.Birthday != nil {
		currentContact.Birthday = *input.Birthday
	}
	if input.Notes != nil {
		currentContact.Notes = *input.Notes
	}
	if input.Emails != nil {
		currentContact.Emails = *input.Emails
	}
	if input.Phones != nil {
		currentContact.Phones = *input.Phones
	}
	if input.Addresses != nil {
		currentContact.Addresses = *input.Addresses
	}
	if input.URLs != nil {
		currentContact.URLs = *input.URLs
	}
	// The dates are rewritten only when the request carries them, so a
	// client's ANNIVERSARY / X-ABDATE lines survive any other edit byte for
	// byte (#254). A dates list is the whole list: without a Birthday entry
	// it removes the birthday unless the request also sends one. A BDAY that
	// is no date was never listed, so the list does not remove it (#274).
	currentContact.Dates = nil
	if input.Dates != nil {
		currentContact.Dates = append([]contact.ContactDate{}, *input.Dates...)
		if _, listed := addressbook.BirthdayOf(stored); listed && input.Birthday == nil {
			currentContact.Birthday = ""
		}
	}

	// 4. Serialize back to vCard, preserving any properties the web UI doesn't
	// manage (CATEGORIES, X-*, IMPP, grouped props, …).
	newVCardData, err := PatchVCard(obj.VCardData, currentContact)
	if err != nil {
		return nil, fmt.Errorf("failed to encode updated vcard: %w", err)
	}

	// 5. Update AddressObject
	obj.VCardData = newVCardData
	obj.ContentLength = len(newVCardData)
	obj.UpdatedAt = time.Now()
	obj.ETag = addressbook.NewETag() // New ETag

	// Rederive denormalized columns from the canonical vCard. Ignoring the
	// parse error here is intentional — if the vCard we just encoded doesn't
	// parse, the storage write below will fail the test anyway.
	_ = obj.PopulateDenormFieldsFromVCard()

	if err := uc.repo.UpdateObject(ctx, obj); err != nil {
		return nil, err
	}
	// UpdateObject atomically advances the address book's sync_token / CTag
	// and appends to the SyncChangeLog; no follow-up UpdateSyncTokens.

	// 7. Return updated contact
	// Map back to response format
	res, _ := ToContact(newVCardData) // Reuse parsed logic
	res.ID = obj.UUID
	res.AddressBookID = fmt.Sprintf("%d", obj.AddressBookID)
	res.Etag = obj.ETag
	res.CreatedAt = obj.CreatedAt
	res.UpdatedAt = obj.UpdatedAt

	return res, nil
}
