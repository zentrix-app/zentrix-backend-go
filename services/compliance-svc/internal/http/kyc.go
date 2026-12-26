package http

import (
	"bytes"
	"image"
	_ "image/jpeg" // accepted document format
	_ "image/png"  // accepted document format
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
	"golang.org/x/text/language"
)

const (
	maxImageBytes = 5 << 20
	maxFieldBytes = 1 << 10
	// maxUploadBytes fits three images and the text fields; nginx allows the same.
	maxUploadBytes = 16 << 20
	maxImageSide   = 12000
	maxImagePixels = 64_000_000
	minImageSide   = 16
	minAge         = 18
	maxAge         = 120
	maxFullName    = 200

	idPassport = "PASSPORT"
)

var (
	idTypes         = []string{"NATIONAL_ID", idPassport, "DRIVER_LICENSE"}
	idNumberPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9 ./-]{2,38}[A-Z0-9]$`)
	textFields      = []string{"full_name", "birth_date", "country", "id_type", "id_number"}
	imageFields     = map[string]string{"id_front": repository.DocIDFront, "id_back": repository.DocIDBack, "selfie": repository.DocSelfie}
	mimeTypes       = map[string]string{"jpeg": "image/jpeg", "png": "image/png"}

	errUploadTooLarge = api.Refuse(http.StatusRequestEntityTooLarge, "file_too_large", "each image may have at most 5 MB")
)

// KYCStatus godoc
// @Summary Get my KYC status
// @Description Status is NONE before the first submission, then PENDING, APPROVED or REJECTED. required tells whether the broker's members need an approved KYC.
// @Tags KYC
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=repository.KYCStatus}
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /kyc [get]
func (h *Handler) KYCStatus(c echo.Context) error {
	s, err := h.repo.KYCStatus(c.Request().Context(), caller(c).TenantID, caller(c).TenantUserID)
	return h.respond(c, http.StatusOK, s, err)
}

// SubmitKYC godoc
// Images stay in memory: identity papers never touch the disk unencrypted.
// @Summary Submit my KYC profile
// @Description Allowed for a first submission or after a rejection. Images are JPEG or PNG, at most 5 MB each and 16 MB for the whole form. An unknown or repeated field is refused.
// @Tags KYC
// @Accept multipart/form-data
// @Produce json
// @Security BearerAuth
// @Param full_name formData string true "Full name, 2 to 200 characters"
// @Param birth_date formData string true "YYYY-MM-DD, at least 18 years old"
// @Param country formData string true "Two-letter country code"
// @Param id_type formData string true "Document type" Enums(NATIONAL_ID, PASSPORT, DRIVER_LICENSE)
// @Param id_number formData string true "Document number, 4 to 40 characters"
// @Param id_front formData file true "Front of the document"
// @Param id_back formData file false "Back of the document, required unless id_type is PASSPORT"
// @Param selfie formData file true "Selfie"
// @Success 201 {object} response.ResponseModel{data=repository.KYCStatus}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "kyc_state_changed: already PENDING or APPROVED"
// @Failure 413 {object} response.ResponseModel "file_too_large"
// @Failure 422 {object} response.ResponseModel "Invalid or missing field, the code names it"
// @Failure 503 {object} response.ResponseModel "encryption_not_configured"
// @Router /kyc [post]
func (h *Handler) SubmitKYC(c echo.Context) error {
	ctx := c.Request().Context()
	select {
	case h.uploads <- struct{}{}:
		defer func() { <-h.uploads }()
	case <-ctx.Done():
		return ctx.Err()
	}
	body := http.MaxBytesReader(c.Response(), c.Request().Body, maxUploadBytes)
	s, err := h.readSubmission(c.Request().Header.Get(echo.HeaderContentType), body)
	if err != nil {
		// Reading the rest lets the proxy pass the refusal on instead of failing on a closed connection.
		_, _ = io.Copy(io.Discard, body)
		return h.fail(c, err)
	}
	if err := h.repo.Submit(ctx, caller(c).TenantID, caller(c).TenantUserID, *s); err != nil {
		return h.fail(c, err)
	}
	status, err := h.repo.KYCStatus(ctx, caller(c).TenantID, caller(c).TenantUserID)
	return h.respond(c, http.StatusCreated, status, err)
}

// readSubmission reads and validates the form; its errors never repeat what the member typed.
func (h *Handler) readSubmission(contentType string, body io.Reader) (*repository.Submission, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return nil, api.BadRequest("a multipart form is required")
	}
	fields, images, err := readForm(body, params["boundary"])
	if err != nil {
		return nil, err
	}
	s := &repository.Submission{IDType: strings.ToUpper(strings.TrimSpace(fields["id_type"]))}
	if s.FullName, err = text("full_name", strings.Join(strings.Fields(fields["full_name"]), " "), 2, maxFullName); err != nil {
		return nil, err
	}
	birth, err := time.Parse(time.DateOnly, strings.TrimSpace(fields["birth_date"]))
	now := h.now().UTC()
	switch {
	case err != nil || birth.After(now) || birth.AddDate(maxAge, 0, 0).Before(now):
		return nil, api.Invalid("invalid_birth_date", "birth_date must be a real date, YYYY-MM-DD")
	case birth.AddDate(minAge, 0, 0).After(now):
		return nil, api.Invalid("under_age", "members must be at least %d years old", minAge)
	}
	s.BirthDate = birth.Format(time.DateOnly)
	if s.Country, err = countryCode(fields["country"]); err != nil {
		return nil, err
	}
	if !slices.Contains(idTypes, s.IDType) {
		return nil, api.Invalid("invalid_id_type", "id_type must be one of %s", strings.Join(idTypes, ", "))
	}
	s.IDNumber = strings.ToUpper(strings.TrimSpace(fields["id_number"]))
	if !idNumberPattern.MatchString(s.IDNumber) {
		return nil, api.Invalid("invalid_id_number", "id_number must have 4 to 40 letters, digits, spaces or . / -")
	}
	for _, field := range []string{"id_front", "id_back", "selfie"} {
		data, ok := images[field]
		if !ok {
			if field == "id_back" && s.IDType == idPassport {
				continue
			}
			return nil, api.Invalid("missing_"+field, "%s is required", field)
		}
		mimeType, err := checkImage(field, data)
		if err != nil {
			return nil, err
		}
		s.Documents = append(s.Documents, repository.Document{Kind: imageFields[field], Mime: mimeType, Data: data})
	}
	return s, nil
}

func countryCode(v string) (string, error) {
	v = strings.ToUpper(strings.TrimSpace(v))
	region, err := language.ParseRegion(v)
	if len(v) != 2 || err != nil || !region.IsCountry() {
		return "", api.Invalid("invalid_country", "country must be a two-letter country code")
	}
	return region.Canonicalize().String(), nil
}

// checkImage trusts only the content: it must start as a JPEG or PNG of sane size, whatever its name and declared type say.
// The pixels are not decoded here, so a small file that expands hugely costs nothing.
func checkImage(field string, data []byte) (string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	mimeType := mimeTypes[format]
	if err != nil || mimeType == "" {
		return "", api.Invalid("invalid_image", "%s must be a JPEG or PNG image", field)
	}
	if cfg.Width < minImageSide || cfg.Height < minImageSide || cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width*cfg.Height > maxImagePixels {
		return "", api.Invalid("invalid_image_size", "%s must be at most %d pixels per side and 64 megapixels", field, maxImageSide)
	}
	return mimeType, nil
}
