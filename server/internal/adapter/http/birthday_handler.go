package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	birthdayuc "github.com/jherrma/caldav-server/internal/usecase/birthday"
	contactdateuc "github.com/jherrma/caldav-server/internal/usecase/contactdate"
)

// BirthdayHandler serves the birthday-calendar settings (#254). Raw JSON, like
// the address-book routes it sits next to.
type BirthdayHandler struct {
	service  *birthdayuc.Service
	upcoming *contactdateuc.UpcomingUseCase
	now      func() time.Time
}

// NewBirthdayHandler builds the handler.
func NewBirthdayHandler(service *birthdayuc.Service, upcoming *contactdateuc.UpcomingUseCase) *BirthdayHandler {
	return &BirthdayHandler{service: service, upcoming: upcoming, now: time.Now}
}

// Defaults and bounds of GET /api/v1/contact-dates/upcoming.
const (
	upcomingDatesDefaultDays  = 30
	upcomingDatesMaxDays      = 366
	upcomingDatesDefaultLimit = 100
)

// UpcomingContactDateResponse is one entry of GET /api/v1/contact-dates/upcoming.
// Every key is always present; years is null without a known year.
type UpcomingContactDateResponse struct {
	ContactID       string `json:"contact_id"`
	Name            string `json:"name"`
	AddressBookID   string `json:"address_book_id"`
	AddressBookName string `json:"address_book_name"`
	Label           string `json:"label"`
	IsBirthday      bool   `json:"is_birthday"`
	Date            string `json:"date"`
	NextOccurrence  string `json:"next_occurrence"`
	Years           *int   `json:"years"`
	DaysUntil       int    `json:"days_until"`
}

// Upcoming lists the contact dates (birthdays, anniversaries, custom dates)
// of every address book the caller can read whose next occurrence is within
// days from today in the caller's time zone, sorted by days until (#254, the
// dashboard widget).
//
// GET /api/v1/contact-dates/upcoming?days=30&limit=100 → raw JSON
// {"dates": [...], "count", "today", "until", "truncated"}; days 1..366
// (default 30), limit 1..500 (default 100); a bad value is 400
// "Invalid 'days' value" / "Invalid 'limit' value".
func (h *BirthdayHandler) Upcoming(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}
	days, ok := intQuery(c.Query("days"), upcomingDatesDefaultDays, upcomingDatesMaxDays)
	if !ok {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid 'days' value"})
	}
	limit, ok := intQuery(c.Query("limit"), upcomingDatesDefaultLimit, contactdateuc.MaxLimit)
	if !ok {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid 'limit' value"})
	}
	out, err := h.upcoming.Execute(c.Context(), contactdateuc.UpcomingInput{
		UserID:  userID,
		Now:     h.now(),
		Horizon: func(today time.Time) time.Time { return today.AddDate(0, 0, days) },
		Limit:   limit,
	})
	if err != nil {
		slog.Error("upcoming contact dates failed", slog.Any("error", err))
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Internal server error"})
	}
	dates := make([]UpcomingContactDateResponse, 0, len(out.Dates))
	for _, d := range out.Dates {
		dates = append(dates, UpcomingContactDateResponse{
			ContactID: d.ContactID, Name: d.Name, AddressBookID: d.AddressBookID, AddressBookName: d.AddressBookName,
			Label: d.Label, IsBirthday: d.IsBirthday, Date: d.Date, NextOccurrence: d.Next.Format("2006-01-02"),
			Years: d.Years, DaysUntil: d.DaysUntil,
		})
	}
	return c.JSON(fiber.Map{
		"dates":     dates,
		"count":     len(dates),
		"today":     out.Today.Format("2006-01-02"),
		"until":     out.Until.Format("2006-01-02"),
		"truncated": out.Truncated,
	})
}

// intQuery parses an optional positive integer query value: empty is def, an
// integer in 1..max is itself, anything else is not ok.
func intQuery(raw string, def, max int) (int, bool) {
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max {
		return 0, false
	}
	return n, true
}

// birthdayVisibilityRequest is the body of PUT …/birthday-calendar.
type birthdayVisibilityRequest struct {
	ShowInBirthdayCalendar *bool `json:"show_in_birthday_calendar"`
}

// SetVisibility stores the reader-side "show in birthday calendar" setting of
// an address book shared with the caller and rebuilds their birthday calendar
// at once.
//
// PUT /api/v1/addressbooks/:id/birthday-calendar  body {"show_in_birthday_calendar": bool}
// → 200 {"show_in_birthday_calendar": bool}; 400 "Invalid request body" /
// "show_in_birthday_calendar is required" / own book; 404 for a book that is
// unknown or not shared with the caller.
func (h *BirthdayHandler) SetVisibility(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}
	var req birthdayVisibilityRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if req.ShowInBirthdayCalendar == nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "show_in_birthday_calendar is required"})
	}
	err = h.service.SetBookShown(c.Context(), userID, c.Params("id"), *req.ShowInBirthdayCalendar)
	switch {
	case errors.Is(err, birthdayuc.ErrBookNotFound):
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Address book not found"})
	case errors.Is(err, birthdayuc.ErrOwnBook):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Your own address books are always in your birthday calendar"})
	case err != nil:
		slog.Error("birthday calendar setting failed", slog.Any("error", err))
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Internal server error"})
	}
	return c.JSON(fiber.Map{"show_in_birthday_calendar": *req.ShowInBirthdayCalendar})
}
