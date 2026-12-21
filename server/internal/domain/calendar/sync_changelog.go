package calendar

import (
	"time"
)

// SyncChangeLog tracks changes to items in a calendar for WebDAV-Sync (RFC 6578)
//
// idx_sync_log_cal_token (calendar_id, sync_token) is the lookup of a
// client's token (#268): with only the calendar_id index, a client holding the
// newest token scanned the calendar's whole log on every poll. Rows older than
// sync.change_log_retention are pruned (PruneChangeLog), except the newest
// such row and the row of the calendar's current token.
type SyncChangeLog struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CalendarID   uint      `gorm:"index;not null;index:idx_sync_log_cal_token,priority:1" json:"calendar_id"`
	ResourcePath string    `gorm:"size:255;not null" json:"resource_path"`
	ResourceUID  string    `gorm:"size:255" json:"resource_uid"`
	ChangeType   string    `gorm:"size:20;not null" json:"change_type"` // created, modified, deleted
	SyncToken    string    `gorm:"index;size:64;not null;index:idx_sync_log_cal_token,priority:2" json:"sync_token"`
	CreatedAt    time.Time `gorm:"index" json:"created_at"`
}

// TableName specifies the table name for SyncChangeLog
func (SyncChangeLog) TableName() string {
	return "sync_change_logs"
}
