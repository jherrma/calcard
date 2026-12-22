package http

import (
	"errors"
	"log/slog"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/usecase/sharing"
)

type AddressBookShareHandler struct {
	createUC        *sharing.CreateAddressBookShareUseCase
	listUC          *sharing.ListAddressBookSharesUseCase
	updateUC        *sharing.UpdateAddressBookShareUseCase
	revokeUC        *sharing.RevokeAddressBookShareUseCase
	addressBookRepo addressbook.Repository
}

func NewAddressBookShareHandler(
	createUC *sharing.CreateAddressBookShareUseCase,
	listUC *sharing.ListAddressBookSharesUseCase,
	updateUC *sharing.UpdateAddressBookShareUseCase,
	revokeUC *sharing.RevokeAddressBookShareUseCase,
	addressBookRepo addressbook.Repository,
) *AddressBookShareHandler {
	return &AddressBookShareHandler{
		createUC:        createUC,
		listUC:          listUC,
		updateUC:        updateUC,
		revokeUC:        revokeUC,
		addressBookRepo: addressBookRepo,
	}
}

// resolveOwnedAddressBookID maps the :id path segment — an address-book UUID
// (#52) — to its internal numeric id, scoped to the caller: a missing or
// non-owned address book yields (0, false), which callers turn into a 404
// (never leaking existence).
func (h *AddressBookShareHandler) resolveOwnedAddressBookID(c fiber.Ctx, userID uint) (uint, bool) {
	ab, err := h.addressBookRepo.GetByUUID(c.Context(), c.Params("id"))
	if err != nil || ab == nil || ab.UserID != userID {
		return 0, false
	}
	return ab.ID, true
}

// addressBookShareError maps an error of the create, update and revoke use
// cases: an unknown share id is a 404 (the body the calendar share routes
// give), a failed share lookup a logged 500 that does not describe it, and
// anything else a 400 with its message.
func addressBookShareError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, sharing.ErrAddressBookShareNotFound):
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, sharing.ErrAddressBookShareLookup):
		slog.Error("address book share request failed",
			slog.String("method", c.Method()),
			slog.String("path", c.Path()),
			slog.Any("error", err),
		)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
	}
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
}

// POST /api/v1/addressbooks/:id/shares
func (h *AddressBookShareHandler) Create(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, ok := h.resolveOwnedAddressBookID(c, u.ID)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}

	var req sharing.CreateAddressBookShareInput
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}
	req.AddressBookID = addressBookID

	output, err := h.createUC.Execute(c.Context(), u.ID, req)
	if err != nil {
		return addressBookShareError(c, err)
	}

	return c.Status(fiber.StatusCreated).JSON(output)
}

// GET /api/v1/addressbooks/:id/shares
func (h *AddressBookShareHandler) List(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, ok := h.resolveOwnedAddressBookID(c, u.ID)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}

	output, err := h.listUC.Execute(c.Context(), u.ID, addressBookID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(output)
}

// PATCH /api/v1/addressbooks/:id/shares/:share_id
func (h *AddressBookShareHandler) Update(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, ok := h.resolveOwnedAddressBookID(c, u.ID)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}
	shareUUID := c.Params("share_id")

	var req sharing.UpdateAddressBookShareInput
	if err := c.Bind().JSON(&req); err != nil {
		if err := h.updateUC.CheckShare(c.Context(), addressBookID, shareUUID); err != nil {
			return addressBookShareError(c, err)
		}
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request"})
	}

	output, err := h.updateUC.Execute(c.Context(), u.ID, addressBookID, shareUUID, req)
	if err != nil {
		return addressBookShareError(c, err)
	}

	return c.JSON(output)
}

// DELETE /api/v1/addressbooks/:id/shares/:share_id
func (h *AddressBookShareHandler) Revoke(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, ok := h.resolveOwnedAddressBookID(c, u.ID)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
	}
	shareUUID := c.Params("share_id")

	if err := h.revokeUC.Execute(c.Context(), u.ID, addressBookID, shareUUID); err != nil {
		return addressBookShareError(c, err)
	}

	return c.SendStatus(fiber.StatusNoContent)
}
