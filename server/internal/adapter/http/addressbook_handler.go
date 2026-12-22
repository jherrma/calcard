package http

import (
	"errors"
	"fmt"

	"github.com/jherrma/caldav-server/internal/adapter/http/dto"

	"github.com/gofiber/fiber/v3"
	domainaddressbook "github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/usecase/addressbook"
)

var _ = domainaddressbook.AddressBook{}

type AddressBookHandler struct {
	createUC        *addressbook.CreateUseCase
	listUC          *addressbook.ListUseCase
	getUC           *addressbook.GetUseCase
	updateUC        *addressbook.UpdateUseCase
	deleteUC        *addressbook.DeleteUseCase
	exportUC        *addressbook.ExportUseCase
	addressBookRepo domainaddressbook.Repository
}

func NewAddressBookHandler(
	createUC *addressbook.CreateUseCase,
	listUC *addressbook.ListUseCase,
	getUC *addressbook.GetUseCase,
	updateUC *addressbook.UpdateUseCase,
	deleteUC *addressbook.DeleteUseCase,
	exportUC *addressbook.ExportUseCase,
	addressBookRepo domainaddressbook.Repository,
) *AddressBookHandler {
	return &AddressBookHandler{
		createUC:        createUC,
		listUC:          listUC,
		getUC:           getUC,
		updateUC:        updateUC,
		deleteUC:        deleteUC,
		exportUC:        exportUC,
		addressBookRepo: addressBookRepo,
	}
}

// resolveOwnedAddressBookID maps the :id path segment — an address-book UUID,
// the canonical external identifier (#52) — to its internal numeric id, but
// only for a book the caller owns: these endpoints and the share routes are
// owner-only (a sharee's GET is a 404 too). An unknown UUID and someone else's
// book are both addressbook.ErrNotFound, which callers turn into the same 404
// before parsing the body, so a foreign book is indistinguishable from a
// missing one whatever the request carries (F05); any other error is a storage
// failure (500). The use cases still enforce ownership themselves.
func resolveOwnedAddressBookID(c fiber.Ctx, repo domainaddressbook.Repository, userID uint) (uint, error) {
	ab, err := repo.GetByUUID(c.Context(), c.Params("id"))
	if err != nil {
		return 0, fmt.Errorf("failed to load address book: %w", err)
	}
	if ab == nil || ab.UserID != userID {
		return 0, addressbook.ErrNotFound
	}
	return ab.ID, nil
}

// addressBookErrorResponse answers a failed address-book request: a book that
// is unknown or not the caller's is a 404, anything unexpected a logged 500
// that does not describe it.
func addressBookErrorResponse(c fiber.Ctx, err error) error {
	if errors.Is(err, addressbook.ErrNotFound) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}
	logRequestFailure(c, "address book request failed", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
}

// POST /api/v1/addressbooks
func (h *AddressBookHandler) Create(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var req dto.CreateAddressBookRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	input := addressbook.CreateInput{
		UserID:      userID,
		Name:        req.Name,
		Description: req.Description,
	}

	ab, err := h.createUC.Execute(c.Context(), input)
	if err != nil {
		// User-input validation failures map to 400; genuine repository
		// errors are a logged 500.
		if errors.Is(err, addressbook.ErrNameRequired) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return addressBookErrorResponse(c, err)
	}

	return c.Status(fiber.StatusCreated).JSON(ab)
}

// GET /api/v1/addressbooks
func (h *AddressBookHandler) List(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	list, err := h.listUC.Execute(c.Context(), userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	return c.JSON(fiber.Map{"addressbooks": list})
}

// GET /api/v1/addressbooks/:id
func (h *AddressBookHandler) Get(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	id, err := resolveOwnedAddressBookID(c, h.addressBookRepo, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	ab, err := h.getUC.Execute(c.Context(), id, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}
	if ab == nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}

	return c.JSON(ab)
}

// PATCH /api/v1/addressbooks/:id
func (h *AddressBookHandler) Update(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	id, err := resolveOwnedAddressBookID(c, h.addressBookRepo, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	var req dto.UpdateAddressBookRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	input := addressbook.UpdateInput{
		ID:          id,
		UserID:      userID,
		Name:        req.Name,
		Description: req.Description,
	}

	ab, err := h.updateUC.Execute(c.Context(), input)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	return c.JSON(ab)
}

// DELETE /api/v1/addressbooks/:id
func (h *AddressBookHandler) Delete(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	id, err := resolveOwnedAddressBookID(c, h.addressBookRepo, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	var req dto.DeleteAddressBookRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	if req.Confirmation != "DELETE" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "confirmation_required"})
	}

	if err := h.deleteUC.Execute(c.Context(), id, userID); err != nil {
		if errors.Is(err, addressbook.ErrLastAddressBook) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return addressBookErrorResponse(c, err)
	}

	return c.SendStatus(fiber.StatusNoContent)
}

// GET /api/v1/addressbooks/:id/export
func (h *AddressBookHandler) Export(c fiber.Ctx) error {
	userID, err := GetUserIDFromContext(c)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	id, err := resolveOwnedAddressBookID(c, h.addressBookRepo, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	data, filename, err := h.exportUC.Execute(c.Context(), id, userID)
	if err != nil {
		return addressBookErrorResponse(c, err)
	}

	c.Set("Content-Type", "text/vcard")
	c.Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	return c.Send(data)
}
