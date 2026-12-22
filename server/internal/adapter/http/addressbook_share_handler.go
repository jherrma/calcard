package http

import (
	"errors"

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

// addressBookShareError maps an error of the address-book share routes: an
// unknown share id is a 404 (the body the calendar share routes give), a
// request the caller can correct a 400 with its message. The rest is
// addressBookErrorResponse: 404 for the book, else a logged 500.
func addressBookShareError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, sharing.ErrAddressBookShareNotFound):
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, sharing.ErrInvalidAddressBookShare):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}
	return addressBookErrorResponse(c, err)
}

// POST /api/v1/addressbooks/:id/shares
func (h *AddressBookShareHandler) Create(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, err := resolveOwnedAddressBookID(c, h.addressBookRepo, u.ID)
	if err != nil {
		return addressBookShareError(c, err)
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
	addressBookID, err := resolveOwnedAddressBookID(c, h.addressBookRepo, u.ID)
	if err != nil {
		return addressBookShareError(c, err)
	}

	output, err := h.listUC.Execute(c.Context(), u.ID, addressBookID)
	if err != nil {
		return addressBookShareError(c, err)
	}

	return c.JSON(output)
}

// PATCH /api/v1/addressbooks/:id/shares/:share_id
func (h *AddressBookShareHandler) Update(c fiber.Ctx) error {
	u := c.Locals("user").(*user.User)
	addressBookID, err := resolveOwnedAddressBookID(c, h.addressBookRepo, u.ID)
	if err != nil {
		return addressBookShareError(c, err)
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
	addressBookID, err := resolveOwnedAddressBookID(c, h.addressBookRepo, u.ID)
	if err != nil {
		return addressBookShareError(c, err)
	}
	shareUUID := c.Params("share_id")

	if err := h.revokeUC.Execute(c.Context(), u.ID, addressBookID, shareUUID); err != nil {
		return addressBookShareError(c, err)
	}

	return c.SendStatus(fiber.StatusNoContent)
}
