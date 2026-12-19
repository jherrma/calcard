package http

import (
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/gofiber/fiber/v3"
	birthdayuc "github.com/jherrma/caldav-server/internal/usecase/birthday"
)

// BirthdayHandler serves the birthday-calendar settings (#254). Raw JSON, like
// the address-book routes it sits next to.
type BirthdayHandler struct {
	service *birthdayuc.Service
}

// NewBirthdayHandler builds the handler.
func NewBirthdayHandler(service *birthdayuc.Service) *BirthdayHandler {
	return &BirthdayHandler{service: service}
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
