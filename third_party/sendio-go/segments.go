package sendio

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

type SegmentsSvc interface {
	CreateWithContext(ctx context.Context, params *CreateSegmentRequest) (CreateSegmentResponse, error)
	Create(params *CreateSegmentRequest) (CreateSegmentResponse, error)
	ListWithOptions(ctx context.Context, options *ListOptions) (ListSegmentsResponse, error)
	ListWithContext(ctx context.Context) (ListSegmentsResponse, error)
	List() (ListSegmentsResponse, error)
	GetWithContext(ctx context.Context, segmentId string) (Segment, error)
	Get(segmentId string) (Segment, error)
	UpdateWithContext(ctx context.Context, segmentId string, params *UpdateSegmentRequest) (UpdateSegmentResponse, error)
	Update(segmentId string, params *UpdateSegmentRequest) (UpdateSegmentResponse, error)
	RemoveWithContext(ctx context.Context, segmentId string) (RemoveSegmentResponse, error)
	Remove(segmentId string) (RemoveSegmentResponse, error)
	ListWithFilters(ctx context.Context, options *ListSegmentsOptions) (ListSegmentsResponse, error)
	PreviewWithContext(ctx context.Context, params *PreviewSegmentRequest) (SegmentPreview, error)
	Preview(params *PreviewSegmentRequest) (SegmentPreview, error)
	RecountWithContext(ctx context.Context, segmentId string) (RecountSegmentResponse, error)
	Recount(segmentId string) (RecountSegmentResponse, error)
	UpdateContactStatusWithContext(ctx context.Context, segmentId, contactId string, params *UpdateSegmentContactRequest) (SegmentContact, error)
	UpdateContactStatus(segmentId, contactId string, params *UpdateSegmentContactRequest) (SegmentContact, error)
}

type SegmentsSvcImpl struct {
	client *Client
}

// SegmentType is the kind of a segment: SegmentTypeManual (a list kept by
// hand, the default) or SegmentTypeRule (its members are decided by its rule).
type SegmentType = string

const (
	SegmentTypeManual SegmentType = "manual"
	SegmentTypeRule   SegmentType = "rule"
)

// SegmentRule is the rule of a rule-based segment: a group (Type "and" or
// "or" with Rules) or one test (Field, Operator, Value).
//
// Field is contact.email, contact.first_name, contact.last_name,
// contact.unsubscribed, contact.created_at, contact.properties.<key>, or for
// an event you send events.<name>.last_at, events.<name>.first_at or
// events.<name>.count. Operators: eq, neq, gt, gte, lt, lte, in, not_in,
// contains, not_contains, starts_with, ends_with, exists, not_exists,
// is_empty, is_not_empty, and on dates more_than_days_ago and
// within_last_days, which take a whole number of days. Groups nest up to 5
// levels; a rule tests at most 250 conditions.
//
//	rule := &sendio.SegmentRule{Type: "and", Rules: []sendio.SegmentRule{
//		{Field: "contact.properties.plan", Operator: "eq", Value: "pro"},
//		{Field: "events.user.logged_in.last_at", Operator: "more_than_days_ago", Value: 30},
//	}}
type SegmentRule struct {
	// Type is "and" or "or" for a group; empty (or "rule") for a test.
	Type     string        `json:"type,omitempty"`
	Rules    []SegmentRule `json:"rules,omitempty"`
	Field    string        `json:"field,omitempty"`
	Operator string        `json:"operator,omitempty"`
	// Value is what the field is compared with: a string, number, bool or a
	// list for in and not_in. Leave it nil for exists, not_exists, is_empty
	// and is_not_empty.
	Value any `json:"value,omitempty"`
}

// SegmentSync says whether the stored members of a rule-based segment match
// its rule now.
type SegmentSync struct {
	// Status is "building" after a create or rule change, "ready" once
	// built, "failed" when the build gave up (Error says why).
	Status    string  `json:"status"`
	SyncedAt  *string `json:"synced_at"`
	NextRunAt *string `json:"next_run_at"`
	Error     *string `json:"error"`
}

type CreateSegmentRequest struct {
	Name string `json:"name"`
	// Type is SegmentTypeManual (the default when empty) or SegmentTypeRule,
	// which needs Rule. It cannot be changed later.
	Type SegmentType  `json:"type,omitempty"`
	Rule *SegmentRule `json:"rule,omitempty"`
	// RunAutomations starts automations (and segment webhooks) for the
	// contacts the first build moves in. Off by default: the build is silent.
	RunAutomations bool `json:"run_automations,omitempty"`
}

type CreateSegmentResponse struct {
	Id     string      `json:"id"`
	Name   string      `json:"name"`
	Object string      `json:"object"`
	Type   SegmentType `json:"type,omitempty"`
	// Sync is set for a rule-based segment (status "building").
	Sync *SegmentSync `json:"sync,omitempty"`
}

// UpdateSegmentRequest renames a segment, or changes the rule of a
// rule-based one (the segment builds again; an unchanged rule does not). At
// least one of Name and Rule is needed.
type UpdateSegmentRequest struct {
	Name string       `json:"name,omitempty"`
	Rule *SegmentRule `json:"rule,omitempty"`
	// RunAutomations starts automations (and segment webhooks) for the
	// contacts the rebuild moves in or out. Off by default.
	RunAutomations bool `json:"run_automations,omitempty"`
}

type UpdateSegmentResponse struct {
	Id     string `json:"id"`
	Object string `json:"object"`
	// Type and Sync are set for a rule-based segment.
	Type SegmentType  `json:"type,omitempty"`
	Sync *SegmentSync `json:"sync,omitempty"`
}

// ListSegmentsOptions filters Segments.ListWithFilters.
type ListSegmentsOptions struct {
	Limit  *int
	After  *string
	Before *string

	// Search matches the segment name.
	Search string

	// Type keeps segments of this type (SegmentTypeManual or SegmentTypeRule).
	Type SegmentType
}

// PreviewSegmentRequest asks who a rule matches now, without saving
// anything.
type PreviewSegmentRequest struct {
	Rule *SegmentRule `json:"rule"`
	// SegmentId (a rule-based segment) also counts who would enter and leave it.
	SegmentId string `json:"segment_id,omitempty"`
}

// SegmentPreview is the answer of Segments.Preview. A preview reads
// contacts for at most 5 seconds: when that runs out, Complete is false and
// every count is scaled from the contacts scanned.
type SegmentPreview struct {
	Object   string `json:"object"`
	Complete bool   `json:"complete"`
	Scanned  int    `json:"scanned"`
	Total    int    `json:"total"`
	Matches  int    `json:"matches"`
	// Entering and Leaving are set with SegmentId: contacts the rule
	// matches that are not members, and members it does not match.
	Entering *int `json:"entering,omitempty"`
	Leaving  *int `json:"leaving,omitempty"`
	// TrackedSince: per event the rule reads, when its history starts (nil
	// when unknown).
	TrackedSince map[string]*string `json:"tracked_since"`
	// NoRecord: per event the rule reads, contacts with no record of it.
	NoRecord map[string]int `json:"no_record"`
}

// RecountSegmentResponse is the answer of Segments.Recount (HTTP 202: the
// next pass does the work).
type RecountSegmentResponse struct {
	Object string       `json:"object"`
	Id     string       `json:"id"`
	Type   SegmentType  `json:"type"`
	Sync   *SegmentSync `json:"sync"`
}

// UpdateSegmentContactRequest sets a contact's status in a segment:
// subscribed, unsubscribed, cleaned or pending.
type UpdateSegmentContactRequest struct {
	Status string `json:"status"`
}

// SegmentContact is a contact's status in one segment.
type SegmentContact struct {
	Object          string  `json:"object"`
	SegmentId       string  `json:"segment_id"`
	ContactId       string  `json:"contact_id"`
	Status          string  `json:"status"`
	StatusChangedAt *string `json:"status_changed_at"`
	CreatedAt       *string `json:"created_at"`
	// Added is true when the call made the contact a member.
	Added bool `json:"added"`
	// Member is false when the contact is not in the segment: unsubscribing
	// or cleaning a contact a rule-based segment does not hold records the
	// opt-out (so a later rule match does not mail it) without adding it.
	Member bool `json:"member"`
}

type RemoveSegmentResponse struct {
	Id      string `json:"id"`
	Object  string `json:"object"`
	Deleted bool   `json:"deleted"`
}

type ListSegmentsResponse struct {
	Object  string    `json:"object"`
	Data    []Segment `json:"data"`
	HasMore bool      `json:"has_more"`
}

type Segment struct {
	Id        string      `json:"id"`
	Name      string      `json:"name"`
	Object    string      `json:"object"`
	CreatedAt string      `json:"created_at"`
	Type      SegmentType `json:"type,omitempty"`
	UpdatedAt string      `json:"updated_at,omitempty"`
	// Rule and Sync are set for a rule-based segment.
	Rule *SegmentRule `json:"rule,omitempty"`
	Sync *SegmentSync `json:"sync,omitempty"`
	// Contacts counts the members and Subscribed the members a broadcast
	// reaches (subscribed in the segment, not unsubscribed from all email).
	// Get counts them now; a list has them for rule-based segments only, as
	// of the last full pass (nil before the first).
	Contacts   *int `json:"contacts,omitempty"`
	Subscribed *int `json:"subscribed,omitempty"`
}

// CreateWithContext creates a new Segment entry based on the given params
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) CreateWithContext(ctx context.Context, params *CreateSegmentRequest) (CreateSegmentResponse, error) {
	path := "segments"

	// Prepare request
	req, err := s.client.NewRequest(ctx, http.MethodPost, path, params)
	if err != nil {
		return CreateSegmentResponse{}, errors.New("[ERROR]: Failed to create Segments.Create request")
	}

	// Build response recipient obj
	segmentsResp := new(CreateSegmentResponse)

	// Send Request
	_, err = s.client.Perform(req, segmentsResp)

	if err != nil {
		return CreateSegmentResponse{}, err
	}

	return *segmentsResp, nil
}

// Create creates a new Segment entry based on the given params
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Create(params *CreateSegmentRequest) (CreateSegmentResponse, error) {
	return s.CreateWithContext(context.Background(), params)
}

// ListWithOptions returns the list of all segments with pagination options
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) ListWithOptions(ctx context.Context, options *ListOptions) (ListSegmentsResponse, error) {
	path := "segments" + buildPaginationQuery(options)

	// Prepare request
	req, err := s.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return ListSegmentsResponse{}, errors.New("[ERROR]: Failed to create Segments.List request")
	}

	segments := new(ListSegmentsResponse)

	// Send Request
	_, err = s.client.Perform(req, segments)

	if err != nil {
		return ListSegmentsResponse{}, err
	}

	return *segments, nil
}

// ListWithContext returns the list of all segments
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) ListWithContext(ctx context.Context) (ListSegmentsResponse, error) {
	return s.ListWithOptions(ctx, nil)
}

// List returns the list of all segments
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) List() (ListSegmentsResponse, error) {
	return s.ListWithContext(context.Background())
}

// RemoveWithContext removes a given segment by id
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) RemoveWithContext(ctx context.Context, segmentId string) (RemoveSegmentResponse, error) {
	path := "segments/" + segmentId

	// Prepare request
	req, err := s.client.NewRequest(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return RemoveSegmentResponse{}, errors.New("[ERROR]: Failed to create Segment.Remove request")
	}

	resp := new(RemoveSegmentResponse)

	// Send Request
	_, err = s.client.Perform(req, resp)

	if err != nil {
		return RemoveSegmentResponse{}, err
	}

	return *resp, nil
}

// Remove removes a given segment entry by id
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Remove(segmentId string) (RemoveSegmentResponse, error) {
	return s.RemoveWithContext(context.Background(), segmentId)
}

// GetWithContext Retrieve a single segment.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) GetWithContext(ctx context.Context, segmentId string) (Segment, error) {
	path := "segments/" + segmentId

	// Prepare request
	req, err := s.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return Segment{}, errors.New("[ERROR]: Failed to create Segment.Get request")
	}

	segment := new(Segment)

	// Send Request
	_, err = s.client.Perform(req, segment)

	if err != nil {
		return Segment{}, err
	}

	return *segment, nil
}

// Get Retrieve a single segment.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Get(segmentId string) (Segment, error) {
	return s.GetWithContext(context.Background(), segmentId)
}

// UpdateWithContext updates a segment by id
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) UpdateWithContext(ctx context.Context, segmentId string, params *UpdateSegmentRequest) (UpdateSegmentResponse, error) {
	if segmentId == "" {
		return UpdateSegmentResponse{}, errors.New("[ERROR]: segmentId cannot be empty")
	}

	if params == nil || (params.Name == "" && params.Rule == nil) {
		return UpdateSegmentResponse{}, errors.New("[ERROR]: Name cannot be empty")
	}

	path := "segments/" + segmentId

	req, err := s.client.NewRequest(ctx, http.MethodPatch, path, params)
	if err != nil {
		return UpdateSegmentResponse{}, errors.New("[ERROR]: Failed to create Segments.Update request")
	}

	segmentsResp := new(UpdateSegmentResponse)

	_, err = s.client.Perform(req, segmentsResp)

	if err != nil {
		return UpdateSegmentResponse{}, err
	}

	return *segmentsResp, nil
}

// Update updates a segment by id
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Update(segmentId string, params *UpdateSegmentRequest) (UpdateSegmentResponse, error) {
	return s.UpdateWithContext(context.Background(), segmentId, params)
}

// ListWithFilters returns segments filtered by name or type, with
// pagination.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) ListWithFilters(ctx context.Context, options *ListSegmentsOptions) (ListSegmentsResponse, error) {
	path := "segments"
	if options != nil {
		query := paginationValues(options.Limit, options.After, options.Before)
		if options.Search != "" {
			query.Set("search", options.Search)
		}
		if options.Type != "" {
			query.Set("type", options.Type)
		}
		if len(query) > 0 {
			path += "?" + query.Encode()
		}
	}
	resp := new(ListSegmentsResponse)
	if err := s.do(ctx, http.MethodGet, path, nil, resp, "List"); err != nil {
		return ListSegmentsResponse{}, err
	}
	return *resp, nil
}

// PreviewWithContext counts who a rule matches now, and with SegmentId who
// would enter and leave that segment, without saving anything. Members may
// call it.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) PreviewWithContext(ctx context.Context, params *PreviewSegmentRequest) (SegmentPreview, error) {
	if params == nil || params.Rule == nil {
		return SegmentPreview{}, errors.New("[ERROR]: Rule cannot be empty")
	}
	resp := new(SegmentPreview)
	if err := s.do(ctx, http.MethodPost, "segments/preview", params, resp, "Preview"); err != nil {
		return SegmentPreview{}, err
	}
	return *resp, nil
}

// Preview counts who a rule matches now, without saving anything.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Preview(params *PreviewSegmentRequest) (SegmentPreview, error) {
	return s.PreviewWithContext(context.Background(), params)
}

// RecountWithContext checks every contact against a rule-based segment's
// rule now and moves the ones that changed, starting their automations.
// The API answers 409 while the segment is being built. Admins only.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) RecountWithContext(ctx context.Context, segmentId string) (RecountSegmentResponse, error) {
	if segmentId == "" {
		return RecountSegmentResponse{}, errors.New("[ERROR]: segmentId cannot be empty")
	}
	resp := new(RecountSegmentResponse)
	if err := s.do(ctx, http.MethodPost, "segments/"+url.PathEscape(segmentId)+"/recount", nil, resp, "Recount"); err != nil {
		return RecountSegmentResponse{}, err
	}
	return *resp, nil
}

// Recount checks every contact against a rule-based segment's rule now.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) Recount(segmentId string) (RecountSegmentResponse, error) {
	return s.RecountWithContext(context.Background(), segmentId)
}

// UpdateContactStatusWithContext sets a contact's status in a segment
// (PATCH /segments/{id}/contacts/{contact}). On a manual segment it adds the
// contact when it is not a member. On a rule-based segment, a contact the
// rule does not hold can only be unsubscribed or cleaned: the answer has
// Member false and records the opt-out; subscribed or pending is refused.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) UpdateContactStatusWithContext(ctx context.Context, segmentId, contactId string, params *UpdateSegmentContactRequest) (SegmentContact, error) {
	if segmentId == "" || contactId == "" {
		return SegmentContact{}, errors.New("[ERROR]: segmentId and contactId cannot be empty")
	}
	if params == nil || params.Status == "" {
		return SegmentContact{}, errors.New("[ERROR]: Status cannot be empty")
	}
	resp := new(SegmentContact)
	path := "segments/" + url.PathEscape(segmentId) + "/contacts/" + url.PathEscape(contactId)
	if err := s.do(ctx, http.MethodPatch, path, params, resp, "UpdateContactStatus"); err != nil {
		return SegmentContact{}, err
	}
	return *resp, nil
}

// UpdateContactStatus sets a contact's status in a segment.
// https://developer.send.io/docs/api
func (s *SegmentsSvcImpl) UpdateContactStatus(segmentId, contactId string, params *UpdateSegmentContactRequest) (SegmentContact, error) {
	return s.UpdateContactStatusWithContext(context.Background(), segmentId, contactId, params)
}

func (s *SegmentsSvcImpl) do(ctx context.Context, method, path string, body, out any, name string) error {
	req, err := s.client.NewRequest(ctx, method, path, body)
	if err != nil {
		return errors.New("[ERROR]: Failed to create Segments." + name + " request")
	}
	_, err = s.client.Perform(req, out)
	return err
}
