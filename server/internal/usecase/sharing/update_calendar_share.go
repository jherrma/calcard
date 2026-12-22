package sharing

import (
	"context"
	"fmt"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
)

type UpdateCalendarShareInput struct {
	Permission string `json:"permission"`
}

type UpdateCalendarShareUseCase struct {
	shareRepo    sharing.CalendarShareRepository
	calendarRepo calendar.CalendarRepository
}

func NewUpdateCalendarShareUseCase(
	shareRepo sharing.CalendarShareRepository,
	calendarRepo calendar.CalendarRepository,
) *UpdateCalendarShareUseCase {
	return &UpdateCalendarShareUseCase{
		shareRepo:    shareRepo,
		calendarRepo: calendarRepo,
	}
}

// CheckShare reports whether the share exists in the calendar, with the errors
// Execute gives. The handler asks it before refusing a malformed body, so that
// an unknown share is a 404 whatever the body says.
func (uc *UpdateCalendarShareUseCase) CheckShare(ctx context.Context, calendarID uint, shareUUID string) error {
	_, err := loadCalendarShare(ctx, uc.shareRepo, calendarID, shareUUID)
	return err
}

func (uc *UpdateCalendarShareUseCase) Execute(ctx context.Context, requestingUserID uint, calendarID uint, shareUUID string, input UpdateCalendarShareInput) (*CreateCalendarShareOutput, error) {
	// 1. Verify ownership
	cal, err := ownedCalendar(ctx, uc.calendarRepo, requestingUserID, calendarID)
	if err != nil {
		return nil, err
	}

	// 2. Get share
	share, err := loadCalendarShare(ctx, uc.shareRepo, calendarID, shareUUID)
	if err != nil {
		return nil, err
	}

	// 3. Validate permission
	if input.Permission != "read" && input.Permission != "read-write" {
		return nil, calendar.Invalidf("invalid permission")
	}

	// 4. Update share
	share.Permission = input.Permission
	share.UpdatedAt = time.Now()

	if err := uc.shareRepo.Update(ctx, share); err != nil {
		return nil, fmt.Errorf("failed to update share: %w", err)
	}

	// 5. Return output
	return &CreateCalendarShareOutput{
		ID:         share.UUID,
		CalendarID: cal.UUID,
		SharedWith: UserInfo{
			ID:          share.SharedWith.UUID,
			Username:    share.SharedWith.Username,
			DisplayName: share.SharedWith.DisplayName,
			Email:       share.SharedWith.Email,
		},
		Permission: share.Permission,
		CreatedAt:  share.CreatedAt,
	}, nil
}
