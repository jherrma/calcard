package repository

import (
	"context"
	"errors"

	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"gorm.io/gorm"
)

type gormCalendarShareRepo struct {
	db *gorm.DB
}

// NewCalendarShareRepository creates a new GORM-based CalendarShare repository
func NewCalendarShareRepository(db *gorm.DB) sharing.CalendarShareRepository {
	return &gormCalendarShareRepo{db: db}
}

func (r *gormCalendarShareRepo) Create(ctx context.Context, share *sharing.CalendarShare) error {
	return r.db.WithContext(ctx).Create(share).Error
}

func (r *gormCalendarShareRepo) GetByUUID(ctx context.Context, uuid string) (*sharing.CalendarShare, error) {
	var share sharing.CalendarShare
	if err := r.db.WithContext(ctx).Where("uuid = ?", uuid).Preload("SharedWith").First(&share).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &share, nil
}

func (r *gormCalendarShareRepo) ListByCalendarID(ctx context.Context, calendarID uint) ([]sharing.CalendarShare, error) {
	var shares []sharing.CalendarShare
	if err := r.db.WithContext(ctx).Where("calendar_id = ?", calendarID).Preload("SharedWith").Find(&shares).Error; err != nil {
		return nil, err
	}
	return shares, nil
}

func (r *gormCalendarShareRepo) FindCalendarsSharedWithUser(ctx context.Context, userID uint) ([]sharing.CalendarShare, error) {
	var shares []sharing.CalendarShare
	if err := r.db.WithContext(ctx).Where("shared_with_id = ?", userID).Preload("Calendar").Preload("Calendar.Owner").Find(&shares).Error; err != nil {
		return nil, err
	}
	return shares, nil
}

func (r *gormCalendarShareRepo) FindCalendarShareForUser(ctx context.Context, userID uint, segment string) (*sharing.CalendarShare, error) {
	var shares []sharing.CalendarShare
	err := r.db.WithContext(ctx).
		Joins("JOIN calendars ON calendars.id = calendar_shares.calendar_id AND calendars.deleted_at IS NULL").
		Where("calendar_shares.shared_with_id = ? AND (calendars.uuid = ? OR calendars.path = ?)", userID, segment, segment).
		Preload("Calendar.Owner").
		Order("calendar_shares.id").
		Limit(1).
		Find(&shares).Error
	if err != nil || len(shares) == 0 {
		return nil, err
	}
	return &shares[0], nil
}

func (r *gormCalendarShareRepo) Update(ctx context.Context, share *sharing.CalendarShare) error {
	return r.db.WithContext(ctx).Save(share).Error
}

func (r *gormCalendarShareRepo) Revoke(ctx context.Context, id uint) error {
	// Hard-delete: the composite unique index (calendar_id, shared_with_id) is
	// not partial on deleted_at, so a soft-deleted row would keep blocking any
	// future re-share of the same (calendar, user) pair.
	return r.db.WithContext(ctx).Unscoped().Delete(&sharing.CalendarShare{}, id).Error
}

func (r *gormCalendarShareRepo) GetByCalendarAndUser(ctx context.Context, calendarID, userID uint) (*sharing.CalendarShare, error) {
	var share sharing.CalendarShare
	if err := r.db.WithContext(ctx).Where("calendar_id = ? AND shared_with_id = ?", calendarID, userID).First(&share).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &share, nil
}
