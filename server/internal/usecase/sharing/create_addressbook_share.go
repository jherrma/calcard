package sharing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
)

type CreateAddressBookShareInput struct {
	AddressBookID  uint   `json:"addressbook_id"`
	UserIdentifier string `json:"user_identifier"` // Email or Username
	Permission     string `json:"permission"`
}

type CreateAddressBookShareOutput struct {
	ID            string    `json:"id"`
	AddressBookID string    `json:"addressbook_id"`
	SharedWith    UserInfo  `json:"shared_with"`
	Permission    string    `json:"permission"`
	CreatedAt     time.Time `json:"created_at"`
}

type CreateAddressBookShareUseCase struct {
	shareRepo       sharing.AddressBookShareRepository
	addressBookRepo addressbook.Repository
	userRepo        user.UserRepository
	birthdays       addressbook.BirthdaySync
}

// WithBirthdaySync rebuilds the sharee's birthday calendar right after a
// share is created (#254). Nil turns it off.
func (uc *CreateAddressBookShareUseCase) WithBirthdaySync(s addressbook.BirthdaySync) *CreateAddressBookShareUseCase {
	uc.birthdays = s
	return uc
}

func NewCreateAddressBookShareUseCase(
	shareRepo sharing.AddressBookShareRepository,
	addressBookRepo addressbook.Repository,
	userRepo user.UserRepository,
) *CreateAddressBookShareUseCase {
	return &CreateAddressBookShareUseCase{
		shareRepo:       shareRepo,
		addressBookRepo: addressBookRepo,
		userRepo:        userRepo,
	}
}

func (uc *CreateAddressBookShareUseCase) Execute(ctx context.Context, requestingUserID uint, input CreateAddressBookShareInput) (*CreateAddressBookShareOutput, error) {
	// 1. Verify address book ownership
	ab, err := ownedAddressBook(ctx, uc.addressBookRepo, requestingUserID, input.AddressBookID)
	if err != nil {
		return nil, err
	}

	// 2. Find target user
	// The lookups answer (nil, nil) for an unknown identifier; an error is a
	// storage failure and must not read as "user not found".
	targetUser, err := uc.userRepo.GetByEmail(ctx, input.UserIdentifier)
	if err != nil {
		return nil, fmt.Errorf("failed to look up user: %w", err)
	}
	if targetUser == nil {
		// Try by username
		targetUser, err = uc.userRepo.GetByUsername(ctx, input.UserIdentifier)
		if err != nil {
			return nil, fmt.Errorf("failed to look up user: %w", err)
		}
	}
	if targetUser == nil {
		return nil, invalidSharef("user '%s' not found", input.UserIdentifier)
	}

	// 3. Validation
	if targetUser.ID == requestingUserID {
		return nil, invalidSharef("cannot share address book with yourself")
	}
	if input.Permission != "read" && input.Permission != "read-write" {
		return nil, invalidSharef("invalid permission")
	}

	// 4. Check existing share
	existing, err := uc.shareRepo.GetByAddressBookAndUser(ctx, input.AddressBookID, targetUser.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up existing share: %w", err)
	}
	if existing != nil {
		return nil, invalidSharef("address book is already shared with this user")
	}

	// 5. Create share
	share := &sharing.AddressBookShare{
		UUID:          uuid.New().String(),
		AddressBookID: input.AddressBookID,
		SharedWithID:  targetUser.ID,
		Permission:    input.Permission,
	}

	if err := uc.shareRepo.Create(ctx, share); err != nil {
		return nil, fmt.Errorf("failed to create share: %w", err)
	}
	if uc.birthdays != nil {
		uc.birthdays.UsersChanged(ctx, targetUser.ID)
	}

	// 6. Return output
	return &CreateAddressBookShareOutput{
		ID:            share.UUID,
		AddressBookID: ab.UUID,
		SharedWith: UserInfo{
			ID:          targetUser.UUID,
			Username:    targetUser.Username,
			DisplayName: targetUser.DisplayName,
			Email:       targetUser.Email,
		},
		Permission: share.Permission,
		CreatedAt:  share.CreatedAt,
	}, nil
}
