package template

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSubject  = 150
	maxTitle    = 120
	maxBody     = 2000
	maxNote     = 1000
	maskedCode  = "••••••"
	logoURL     = "https://app.zentrix.cash/assets/icons/icon-192x192.png"
	appURL      = "https://app.zentrix.cash"
	placeholder = `\{\{\s*([a-zA-Z0-9_]+)\s*\}\}`
)

var placeholderRE = regexp.MustCompile(placeholder)

// ErrContent wraps every reason an edited text is refused; its message is shown to the admin.
var ErrContent = errors.New("nội dung email không hợp lệ")

// Clean trims c and checks its lengths and placeholders.
func (d Definition) Clean(c Content) (Content, error) {
	for _, f := range []struct {
		name     string
		value    *string
		max      int
		required bool
		oneLine  bool
	}{
		{"tiêu đề thư", &c.Subject, maxSubject, true, true},
		{"tiêu đề lớn", &c.Title, maxTitle, true, true},
		{"nội dung", &c.Body, maxBody, true, false},
		{"ghi chú", &c.Note, maxNote, false, false},
	} {
		v := strings.TrimSpace(strings.ReplaceAll(*f.value, "\r\n", "\n"))
		*f.value = v
		switch {
		case f.required && v == "":
			return c, fmt.Errorf("%w: %s đang trống", ErrContent, f.name)
		case utf8.RuneCountInString(v) > f.max:
			return c, fmt.Errorf("%w: %s dài quá %d ký tự", ErrContent, f.name, f.max)
		case strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && (f.oneLine || r != '\n') }):
			return c, fmt.Errorf("%w: %s có ký tự không hợp lệ", ErrContent, f.name)
		}
		for _, m := range placeholderRE.FindAllStringSubmatch(v, -1) {
			if !d.has(m[1]) {
				return c, fmt.Errorf("%w: %s dùng biến không có là {{%s}}", ErrContent, f.name, m[1])
			}
		}
		if rest := placeholderRE.ReplaceAllString(v, ""); strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
			return c, fmt.Errorf("%w: %s có biến viết sai, hãy viết dạng {{ten_bien}}", ErrContent, f.name)
		}
	}
	return c, nil
}

func (d Definition) has(name string) bool {
	for _, v := range d.Variables {
		if v.Name == name {
			return true
		}
	}
	return false
}

func text(data map[string]any, name string) string {
	if v, ok := data[name]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
	return ""
}

// fill replaces placeholders in one pass, so a value that looks like a placeholder stays as it is.
func fill(s string, data map[string]any) string {
	return placeholderRE.ReplaceAllStringFunc(s, func(m string) string {
		return text(data, placeholderRE.FindStringSubmatch(m)[1])
	})
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// LogSubject is the subject with any one-time code masked.
func (d Definition) LogSubject(c Content, data map[string]any) string {
	safe := d.Pick(data)
	if d.Secret != "" {
		safe[d.Secret] = maskedCode
	}
	return oneLine(fill(c.Subject, safe))
}

type viewRow struct{ Label, Value, Href string }

type view struct {
	Title, Preheader, Highlight, Code, Note, LogoURL, AppURL string
	Paragraphs                                               []string
	Rows                                                     []viewRow
}

// Render builds the email; every value is escaped, so neither content nor data can add HTML.
func (d Definition) Render(c Content, data map[string]any) (*RenderedEmail, error) {
	v := view{Title: fill(c.Title, data), Note: fill(c.Note, data), LogoURL: logoURL, AppURL: appURL}
	if d.Secret != "" {
		if v.Code = text(data, d.Secret); v.Code == "" {
			return nil, fmt.Errorf("missing %s in template data", strings.ReplaceAll(d.Secret, "_", " "))
		}
	}
	if d.highlight != "" {
		v.Highlight = fill(d.highlight, data)
	}
	for _, p := range strings.Split(fill(c.Body, data), "\n") {
		if p = strings.TrimSpace(p); p != "" {
			v.Paragraphs = append(v.Paragraphs, p)
		}
	}
	if len(v.Paragraphs) > 0 {
		v.Preheader = v.Paragraphs[0]
	}
	for _, r := range d.rows {
		value := text(data, r.variable)
		if value == "" {
			continue
		}
		row := viewRow{Label: r.label, Value: value}
		if r.linkPrefix != "" {
			row.Href = r.linkPrefix + value
		}
		if r.format != "" {
			row.Value = fmt.Sprintf(r.format, value)
		}
		v.Rows = append(v.Rows, row)
	}

	var buf bytes.Buffer
	if err := layout.Execute(&buf, v); err != nil {
		return nil, err
	}
	return &RenderedEmail{Subject: oneLine(fill(c.Subject, data)), HTMLBody: buf.String(), TextBody: v.plain()}, nil
}

func (v view) plain() string {
	parts := []string{v.Title}
	parts = append(parts, v.Paragraphs...)
	if v.Code != "" {
		parts = append(parts, "Mã: "+v.Code)
	}
	if v.Highlight != "" {
		parts = append(parts, v.Highlight)
	}
	var rows []string
	for _, r := range v.Rows {
		rows = append(rows, r.Label+": "+r.Value)
	}
	if len(rows) > 0 {
		parts = append(parts, strings.Join(rows, "\n"))
	}
	if v.Note != "" {
		parts = append(parts, v.Note)
	}
	return strings.Join(parts, "\n\n")
}

// layout uses tables and inline styles only: Gmail and Outlook drop most other CSS.
var layout = template.Must(template.New("email").Parse(`<!doctype html>
<html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light"><meta name="supported-color-schemes" content="light"><title>{{.Title}}</title></head>
<body style="margin:0;padding:0;background-color:#f3f5f6;-webkit-text-size-adjust:100%">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;color:#f3f5f6">{{.Preheader}}</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f3f5f6" style="background-color:#f3f5f6"><tr><td align="center" style="padding:40px 12px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:520px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#0a1117">
<tr><td style="padding:0 4px 20px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td style="padding-right:10px"><img src="{{.LogoURL}}" width="32" height="32" alt="" style="display:block;border:0;border-radius:8px"></td>
<td style="font-size:18px;line-height:32px;font-weight:700;color:#0a1117">Zentrix</td></tr></table></td></tr>
<tr><td bgcolor="#ffffff" style="background-color:#ffffff;border:1px solid #e1e6e9;border-radius:16px;padding:36px 28px">
<h1 style="margin:0 0 10px;font-size:24px;line-height:32px;font-weight:700;color:#0a1117">{{.Title}}</h1>
{{range .Paragraphs}}<p style="margin:0 0 12px;font-size:15px;line-height:24px;color:#475467;word-break:break-word">{{.}}</p>
{{end}}{{if .Code}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:16px"><tr><td align="center" bgcolor="#0a1117" style="background-color:#0a1117;border-radius:12px;padding:28px 4px 28px 14px;font-family:'SF Mono',Menlo,Consolas,'Courier New',monospace;font-size:38px;line-height:46px;font-weight:700;letter-spacing:10px;color:#00ff7f">{{.Code}}</td></tr></table>
{{end}}{{if .Highlight}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:16px"><tr><td align="center" bgcolor="#0a1117" style="background-color:#0a1117;border-radius:12px;padding:26px 12px;font-size:28px;line-height:36px;font-weight:700;color:#00ff7f;word-break:break-word">{{.Highlight}}</td></tr></table>
{{end}}{{if .Rows}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:24px;font-size:14px;line-height:20px">
{{range .Rows}}<tr><td style="padding:11px 12px 11px 0;border-bottom:1px solid #edf0f2;color:#5b6876;white-space:nowrap;vertical-align:top">{{.Label}}</td><td align="right" style="padding:11px 0;border-bottom:1px solid #edf0f2;font-weight:600;color:#0a1117;word-break:break-all">{{if .Href}}<a href="{{.Href}}" style="color:#008744;text-decoration:underline">{{.Value}}</a>{{else}}{{.Value}}{{end}}</td></tr>
{{end}}</table>
{{end}}{{if .Note}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:24px"><tr><td bgcolor="#f6f8f9" style="background-color:#f6f8f9;border-radius:10px;padding:16px 18px;font-size:13px;line-height:21px;color:#475467">{{.Note}}</td></tr></table>
{{end}}</td></tr>
<tr><td align="center" style="padding:24px 16px 0;font-size:12px;line-height:19px;color:#5b6876">Email tự động, vui lòng không trả lời.<br><a href="{{.AppURL}}" style="color:#5b6876;text-decoration:underline">app.zentrix.cash</a></td></tr>
</table></td></tr></table></body></html>`))
