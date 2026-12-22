package mcp

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	contactdateuc "github.com/jherrma/caldav-server/internal/usecase/contactdate"
)

// Defaults and bounds of list_upcoming_birthdays (#254).
const (
	// birthdayDefaultLimit is the default page.
	birthdayDefaultLimit = 50
	// birthdayMaxDays caps the look-ahead: a year and a day covers every
	// birthday once.
	birthdayMaxDays = 366
	// birthdayDefaultDays is the default look-ahead, about six months. A
	// fixed day count, not AddDate(0, 6, 0): that overflows a short month
	// (Aug 31 plus six months is "Feb 31", which normalises to Mar 3).
	birthdayDefaultDays = 183
)

// listUpcomingBirthdaysTool is list_upcoming_birthdays: the contacts whose
// next birthday falls within the horizon, from every readable address book.
var listUpcomingBirthdaysTool = Tool{
	Name: "list_upcoming_birthdays",
	Description: "List contacts whose next birthday falls within the look-ahead horizon (183 days, about " +
		"six months, by default; days overrides it), across every address book the user can read, shared ones " +
		"included, or only the one given by address_book_id. Sorted by days until the birthday. " +
		"Each result has the contact id, name, birthday (YYYY-MM-DD, or --MM-DD without a year), " +
		"next occurrence, the age they turn (null when the year is unknown) and days until it. " +
		"A Feb 29 birthday falls on Feb 28 in other years. With include_other_dates the answer is " +
		"\"dates\" instead of \"birthdays\" and also holds the contacts' other dates (anniversaries " +
		"and other labelled dates), each with its label, kind (birthday, anniversary or other), date, next occurrence, the years " +
		"completed (null when unknown or for a one-off date) and days until it.",
	InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "address_book_id": {"type": "string", "description": "Address book UUID from list_address_books; omit to search every readable address book"},
    "days": {"type": "integer", "minimum": 1, "maximum": 366, "description": "Look-ahead in days from today (today counts); default 183"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 500, "description": "Maximum results, default 50, max 500"},
    "include_other_dates": {"type": "boolean", "description": "Also list anniversaries and other labelled contact dates (answered as \"dates\"); default false, birthdays only"}
  },
  "additionalProperties": false
}`),
}

// contactDateView is one result of list_upcoming_birthdays with
// include_other_dates: the shape GET /api/v1/contact-dates/upcoming (the
// dashboard widget) answers.
type contactDateView struct {
	ContactID       string `json:"contact_id"`
	Name            string `json:"name"`
	AddressBookID   string `json:"address_book_id"`
	AddressBookName string `json:"address_book_name"`
	Label           string `json:"label"`
	Kind            string `json:"kind"`
	Date            string `json:"date"`
	NextOccurrence  string `json:"next_occurrence"`
	Years           *int   `json:"years"`
	DaysUntil       int    `json:"days_until"`
}

// birthdayView is one result of list_upcoming_birthdays.
type birthdayView struct {
	ContactID      string `json:"contact_id"`
	Name           string `json:"name"`
	AddressBookID  string `json:"address_book_id"`
	Birthday       string `json:"birthday"`
	NextOccurrence string `json:"next_occurrence"`
	Age            *int   `json:"age"`
	DaysUntil      int    `json:"days_until"`
}

func (s *Server) registerBirthdayTools() {
	s.register(listUpcomingBirthdaysTool, s.toolListUpcomingBirthdays)
}

func (s *Server) toolListUpcomingBirthdays(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		AddressBookID *string `json:"address_book_id"`
		Days          *int    `json:"days"`
		Limit         *int    `json:"limit"`
		IncludeOther  bool    `json:"include_other_dates"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}
	if in.Days != nil && (*in.Days < 1 || *in.Days > birthdayMaxDays) {
		return errorResult("days must be an integer between 1 and " + strconv.Itoa(birthdayMaxDays) + "."), nil
	}
	limit := birthdayDefaultLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > contactdateuc.MaxLimit {
			return errorResult("limit must be an integer between 1 and " + strconv.Itoa(contactdateuc.MaxLimit) + "."), nil
		}
		limit = *in.Limit
	}
	days := birthdayDefaultDays
	if in.Days != nil {
		days = *in.Days
	}
	horizon := func(today time.Time) time.Time { return today.AddDate(0, 0, days) }
	bookID := ""
	if in.AddressBookID != nil {
		bookID = *in.AddressBookID
		if bookID == "" {
			return errorResult("address_book_id must not be empty; omit it to search every readable address book."), nil
		}
	}

	out, err := s.deps.ContactDatesUpcoming.Execute(cc.ctx, contactdateuc.UpcomingInput{
		UserID:          cc.userID,
		AddressBookUUID: bookID,
		Now:             cc.now,
		Horizon:         horizon,
		BirthdaysOnly:   !in.IncludeOther,
		Limit:           limit,
	})
	if errors.Is(err, contactdateuc.ErrAddressBookNotFound) {
		return errorResult("No address book with id " + bookID + " is readable by you."), nil
	}
	if err != nil {
		return toolInternalError("list_upcoming_birthdays", err), nil
	}

	window := map[string]interface{}{
		"has_more": out.Truncated,
		"today":    out.Today.Format("2006-01-02"),
		"until":    out.Until.Format("2006-01-02"),
	}
	if in.IncludeOther {
		dates := make([]contactDateView, 0, len(out.Dates))
		for _, d := range out.Dates {
			dates = append(dates, contactDateView{
				ContactID:       d.ContactID,
				Name:            d.Name,
				AddressBookID:   d.AddressBookID,
				AddressBookName: d.AddressBookName,
				Label:           d.Label,
				Kind:            string(d.Kind),
				Date:            d.Date,
				NextOccurrence:  d.Next.Format("2006-01-02"),
				Years:           d.Years,
				DaysUntil:       d.DaysUntil,
			})
		}
		window["dates"] = dates
		window["count"] = len(dates)
		return jsonText(window)
	}

	views := make([]birthdayView, 0, len(out.Dates))
	for _, d := range out.Dates {
		views = append(views, birthdayView{
			ContactID:      d.ContactID,
			Name:           d.Name,
			AddressBookID:  d.AddressBookID,
			Birthday:       d.Date,
			NextOccurrence: d.Next.Format("2006-01-02"),
			Age:            d.Years,
			DaysUntil:      d.DaysUntil,
		})
	}
	window["birthdays"] = views
	window["count"] = len(views)
	return jsonText(window)
}
