package http

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"slices"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
)

// readForm streams the parts into memory, each within its own limit. An unknown or repeated part is refused.
// http.Request.ParseMultipartForm is not used because it writes large files to a temporary directory.
func readForm(body io.Reader, boundary string) (fields map[string]string, images map[string][]byte, err error) {
	fields, images = map[string]string{}, map[string][]byte{}
	mr := multipart.NewReader(body, boundary)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return fields, images, nil
		}
		if err != nil {
			return nil, nil, formError(err)
		}
		name := part.FormName()
		_, isImage := imageFields[name]
		if !isImage && !slices.Contains(textFields, name) {
			return nil, nil, api.BadRequest("the form has an unknown field")
		}
		limit := int64(maxFieldBytes)
		if isImage {
			limit = maxImageBytes
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return nil, nil, formError(err)
		}
		_, dupField := fields[name]
		_, dupImage := images[name]
		switch {
		case dupField || dupImage:
			return nil, nil, api.BadRequest("%s is repeated", name)
		case int64(len(data)) > limit && isImage:
			return nil, nil, errUploadTooLarge
		case int64(len(data)) > limit:
			return nil, nil, api.Invalid("invalid_"+name, "%s is too long", name)
		case isImage:
			images[name] = data
		default:
			fields[name] = string(data)
		}
	}
}

func formError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errUploadTooLarge
	}
	return api.BadRequest("the form cannot be read")
}
