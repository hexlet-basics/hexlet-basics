// Package amocrm adapts lead snapshots to amoCRM's unsorted-forms HTTP API.
package amocrm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/samber/lo"

	"hexletbasics/internal/amocrm/generated"
	"hexletbasics/internal/events"
)

const (
	leadPipelineID       int64 = 9_614_774
	responsibleUserID    int64 = 7_877_026
	maxErrorMessageBytes       = 8 << 10
	source                     = "lead_form"
)

// Client sends lead-created snapshots to amoCRM.
type Client struct {
	baseURL string
	token   string
	api     *generated.Client
	http    *http.Client
	payload payloadBuilder
	initErr error
}

// requestTimeout bounds one request to amoCRM.
const requestTimeout = 15 * time.Second

// The ids of the custom fields of an amoCRM lead in the Hexlet account, which
// the reports there are built on; the lead carries each under its code.
const (
	fieldUTMContent  = 316_913
	fieldUTMMedium   = 316_915
	fieldUTMCampaign = 316_917
	fieldUTMSource   = 316_919
	fieldUTMTerm     = 316_921
	fieldUTMReferrer = 316_923
	fieldReferrer    = 316_927
	fieldFrom        = 316_937
	fieldYMUID       = 316_941
	fieldYMCounter   = 316_943
	fieldGCLID       = 316_945
	fieldYCLID       = 316_947
	fieldFBCLID      = 316_949
	fieldGAUTM       = 957_711
	// fieldSourceForm has no code in amoCRM, only an id.
	fieldSourceForm = 936_587
)

// NewClient builds the external integration adapter.
func NewClient(baseURL, token, ymCounter string) *Client {
	client := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http: &http.Client{
			Timeout: requestTimeout,
			// Redirects from an account-specific endpoint indicate configuration
			// drift. Do not turn one River attempt into multiple HTTP requests.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		payload: newPayloadBuilder(ymCounter),
		api:     nil,
		initErr: nil,
	}

	api, err := generated.NewClient(
		client.baseURL,
		bearerToken(token),
		generated.WithClient(statusClient{http: client.http}),
	)
	if err != nil {
		client.initErr = errs.Wrapf(err, "initialize amoCRM client")

		return client
	}

	client.api = api

	return client
}

// CreateLead creates an unsorted form lead. River owns retries around this
// network call; the generated client deliberately uses a plain http.Client.
func (c *Client) CreateLead(ctx context.Context, event events.LeadCreated) error {
	if c.baseURL == "" || c.token == "" {
		return newRequestError(0, "amoCRM is not configured", nil, false)
	}

	if c.initErr != nil {
		return newRequestError(0, "amoCRM client initialization failed", c.initErr, false)
	}

	body := []generated.UnsortedFormCreateItem{c.payload.build(event)}

	// An empty Accept is not sent: amoCRM picks hal+json for success and json for errors,
	// and the generated decoder takes both.
	_, err := c.api.UnsortedLeadsCreateForms(ctx, body, generated.UnsortedLeadsCreateFormsParams{})
	if err != nil {
		return classifyRequestError(err)
	}

	return nil
}

type payloadBuilder struct {
	ymCounter string
}

func newPayloadBuilder(ymCounter string) payloadBuilder {
	return payloadBuilder{ymCounter: ymCounter}
}

func (b payloadBuilder) build(event events.LeadCreated) generated.UnsortedFormCreateItem {
	contact := generated.ContactCreate{
		Name: generated.NewOptString(lo.CoalesceOrEmpty(
			lo.FromPtr(event.FirstName),
			lo.FromPtr(event.Email),
			lo.FromPtr(event.Phone),
			lo.FromPtr(event.Telegram),
			lo.FromPtr(event.WhatsApp),
			"Unknown",
		)),
		FirstName: optString(event.FirstName),
		LastName:  optString(event.LastName),
		CustomFieldsValues: customFields(
			customField{
				code:  "EMAIL",
				value: event.Email,
				id:    0,
			},
			customField{
				code:  "PHONE",
				value: event.Phone,
				id:    0,
			},
		),
	}
	landing := landingQuery(event.LandingPage)
	lead := generated.LeadCreate{
		Name:              generated.NewOptString(lo.CoalesceOrEmpty(lo.FromPtr(event.Email), "Lead from "+source)),
		PipelineID:        generated.NewOptInt64(leadPipelineID),
		ResponsibleUserID: generated.NewOptInt64(responsibleUserID),
		CustomFieldsValues: customFields(
			customField{id: fieldUTMContent, code: "UTM_CONTENT", value: event.UTMContent},
			customField{id: fieldUTMMedium, code: "UTM_MEDIUM", value: event.UTMMedium},
			customField{id: fieldUTMCampaign, code: "UTM_CAMPAIGN", value: event.UTMCampaign},
			customField{id: fieldUTMSource, code: "UTM_SOURCE", value: event.UTMSource},
			customField{id: fieldUTMTerm, code: "UTM_TERM", value: event.UTMTerm},
			customField{id: fieldUTMReferrer, code: "UTM_REFERRER", value: event.Referrer},
			customField{id: fieldReferrer, code: "REFERRER", value: event.Referrer},
			customField{id: fieldFrom, code: "FROM", value: landing("from")},
			customField{id: fieldYMUID, code: "_YM_UID", value: event.YMClientID},
			customField{id: fieldYMCounter, code: "_YM_COUNTER", value: new(b.ymCounter)},
			customField{id: fieldGCLID, code: "GCLID", value: landing("gclid")},
			// Legacy sent the Metrika client id here ahead of the landing
			// page's yclid; kept as is, since amoCRM reports are built on it.
			customField{id: fieldYCLID, code: "YCLID", value: lo.CoalesceOrEmpty(event.YMClientID, landing("yclid"))},
			customField{id: fieldFBCLID, code: "FBCLID", value: landing("fbclid")},
			customField{id: fieldGAUTM, code: "GA_UTM", value: landing("ga_utm")},
			// The source-form field has no code in amoCRM, only an id.
			customField{
				id:    fieldSourceForm,
				value: new(source),
				code:  "",
			},
		),
	}

	return generated.UnsortedFormCreateItem{
		SourceUID:  fmt.Sprintf("%s-%d", source, event.LeadID),
		SourceName: source,
		Metadata: generated.FormMetadata{
			FormID:     generated.NewOptFormMetadataFormID(generated.NewStringFormMetadataFormID(source)),
			FormName:   generated.NewOptString(source),
			FormPage:   optString(event.LandingPage),
			FormSentAt: generated.NewOptInt64(event.OccurredAt.Unix()),
			IP:         optString(ipv4(event.IP)),
			Referer:    optString(event.Referrer),
		},
		Embedded: generated.NewOptUnsortedEmbeddedCreate(generated.UnsortedEmbeddedCreate{
			Contacts: []generated.ContactCreate{contact},
			Leads:    []generated.LeadCreate{lead},
		}),
	}
}

// landingQuery reads the click ids legacy parsed out of the landing page's
// query string. A page that does not parse contributes nothing.
func landingQuery(landingPage *string) func(key string) *string {
	var query url.Values

	parsed, err := url.Parse(lo.FromPtr(landingPage))
	if err == nil {
		query = parsed.Query()
	}

	return func(key string) *string {
		value := query.Get(key)
		if value == "" {
			return nil
		}

		return &value
	}
}

// ipv4 keeps only an IPv4 address: amoCRM rejects IPv6 in the form metadata.
func ipv4(ip *string) *string {
	addr, err := netip.ParseAddr(lo.FromPtr(ip))
	if err != nil || !addr.Unmap().Is4() {
		return nil
	}

	return new(addr.Unmap().String())
}

type customField struct {
	id    int64
	code  string
	value *string
}

func customFields(fields ...customField) []generated.CustomFieldValue {
	return lo.FilterMap(fields, func(input customField, _ int) (generated.CustomFieldValue, bool) {
		value := lo.FromPtr(input.value)
		if value == "" {
			return generated.CustomFieldValue{}, false
		}

		field := generated.CustomFieldValue{
			Values: []generated.CustomFieldValueItem{
				{Value: generated.NewStringCustomFieldValueItemValue(value)},
			},
		}
		if input.code != "" {
			field.FieldCode = generated.NewOptString(input.code)
		}

		if input.id != 0 {
			field.FieldID = generated.NewOptInt64(input.id)
		}

		return field, true
	})
}

// bearerToken is the generated client's security source: amoCRM long-lived
// integration tokens are static, so every operation gets the same value.
type bearerToken string

func (t bearerToken) BearerAuth(context.Context, generated.OperationName) (generated.BearerAuth, error) {
	return generated.BearerAuth{Token: string(t)}, nil
}

// statusClient sits between the generated client and net/http so every
// failure is classified here, where the HTTP status is still known. ogen only
// decodes the contract's application/problem+json errors; any other non-2xx
// (an HTML 502 from a proxy, a plain-text 401, a redirect that is not
// followed) would otherwise reach the caller as a status-less content-type
// error.
type statusClient struct {
	http *http.Client
}

// Do marks transport failures retryable (the request may not have reached
// amoCRM) and turns undescribed non-2xx responses into status-classified
// errors, so the only errors left for the generated decoder to produce come
// from responses amoCRM accepted.
func (c statusClient) Do(request *http.Request) (*http.Response, error) {
	response, err := c.http.Do(request) //nolint:gosec // G704: the host is the configured amoCRM subdomain, never request input
	if err != nil {
		return nil, newRequestError(0, "send amoCRM lead", err, true)
	}

	if response.StatusCode < http.StatusMultipleChoices || isProblem(response) {
		return response, nil
	}
	defer func() { _ = response.Body.Close() }()

	// A failed read leaves a truncated message; the status still classifies the
	// error, and the read failure rides along as its cause.
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxErrorMessageBytes))

	return nil, newRequestError(
		response.StatusCode,
		strings.ToValidUTF8(string(body), ""),
		readErr,
		isRetryableStatus(response.StatusCode),
	)
}

// isProblem mirrors the contract's error media type: those bodies are left to
// the generated decoder, which returns them as ProblemDetailsStatusCode.
func isProblem(response *http.Response) bool {
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))

	return err == nil && mediaType == "application/problem+json"
}

type requestError struct {
	statusCode int
	message    string
	cause      error
	retryable  bool
}

func newRequestError(statusCode int, message string, cause error, retryable bool) *requestError {
	return &requestError{
		statusCode: statusCode,
		message:    truncate(message, maxErrorMessageBytes),
		cause:      cause,
		retryable:  retryable,
	}
}

func (e *requestError) Error() string {
	if e.statusCode != 0 {
		return fmt.Sprintf("amoCRM returned %d: %s", e.statusCode, e.message)
	}

	if e.cause != nil {
		return fmt.Sprintf("%s: %s", e.message, truncate(e.cause.Error(), maxErrorMessageBytes))
	}

	return e.message
}

func (e *requestError) Unwrap() error {
	return e.cause
}

// Retryable reports whether another River attempt can plausibly succeed.
func (e *requestError) Retryable() bool {
	return e.retryable
}

// classifyRequestError maps the generated client's errors onto River's retry
// decision. Transport and undescribed-status errors were already classified by
// statusClient.
func classifyRequestError(err error) error {
	if classified, ok := errors.AsType[*requestError](err); ok {
		return classified
	}

	if problem, ok := errors.AsType[*generated.ProblemDetailsStatusCode](err); ok {
		return newRequestError(
			problem.StatusCode,
			joinProblem(problem.Response.Title, problem.Response.Detail),
			err,
			isRetryableStatus(problem.StatusCode),
		)
	}
	// What remains is either a request that could not be encoded (a bug) or a
	// 2xx whose body did not decode. amoCRM has accepted the lead in the second
	// case, so a retry would create a duplicate: fail permanently instead.
	return newRequestError(0, "read amoCRM response", err, false)
}

func isRetryableStatus(statusCode int) bool {
	return statusCode == http.StatusRequestTimeout ||
		statusCode == http.StatusTooManyRequests ||
		statusCode >= http.StatusInternalServerError && statusCode <= 599
}

func joinProblem(title, detail generated.OptString) string {
	parts := lo.Compact([]string{title.Or(""), detail.Or("")})
	if len(parts) == 0 {
		return "request failed"
	}

	return strings.Join(parts, ": ")
}

// truncate cuts to at most limit bytes without splitting a rune: the message
// lands in a River job error (jsonb) and Sentry, and a Cyrillic body cut
// mid-rune is invalid UTF-8.
func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}

	return strings.ToValidUTF8(value[:limit], "")
}

// optString keeps nil out of the request: ogen has no pointer constructor for
// its Opt types, and an unset Opt field is omitted from the JSON body.
func optString(value *string) generated.OptString {
	if value == nil {
		return generated.OptString{}
	}

	return generated.NewOptString(*value)
}
