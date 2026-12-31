package sendio

import (
	"context"
	"net/http"
)

type EventSchemaType = string

const (
	EventSchemaTypeString  EventSchemaType = "string"
	EventSchemaTypeNumber  EventSchemaType = "number"
	EventSchemaTypeBoolean EventSchemaType = "boolean"
	EventSchemaTypeDate    EventSchemaType = "date"
)

type CreateEventRequest struct {
	Name   string            `json:"name"`
	Schema map[string]string `json:"schema,omitempty"`
}

type CreateEventResponse struct {
	Object string `json:"object"`
	Id     string `json:"id"`
}

type UpdateEventRequest struct {
	Schema map[string]string `json:"schema,omitempty"`
}

type UpdateEventResponse struct {
	Object string `json:"object"`
	Id     string `json:"id"`
}

type DeleteEventResponse struct {
	Object  string `json:"object"`
	Id      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

type SendEventRequest struct {
	Event     string         `json:"event"`
	ContactId string         `json:"contact_id,omitempty"`
	Email     string         `json:"email,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
	// OccurredAt is when the event happened (RFC 3339), for a sender that
	// delivers late: within the last 7 days (older history goes through
	// Events.Import). Segment rules read it; automations still start now.
	// Empty means now.
	OccurredAt string `json:"occurred_at,omitempty"`
}

// ImportEventsRequest loads the history of events that happened before you
// sent them, for segment rules: 1 to 1000 items per request.
type ImportEventsRequest struct {
	Events []ImportEventItem `json:"events"`
}

// ImportEventItem is one contact's history of one event. Give ContactId or
// Email. LastAt and FirstAt are an RFC 3339 time or a date (YYYY-MM-DD,
// taken as UTC), FirstAt <= LastAt <= now; FirstAt defaults to LastAt and
// Count to 1.
type ImportEventItem struct {
	Event     string `json:"event"`
	ContactId string `json:"contact_id,omitempty"`
	Email     string `json:"email,omitempty"`
	LastAt    string `json:"last_at"`
	FirstAt   string `json:"first_at,omitempty"`
	Count     int    `json:"count,omitempty"`
}

// ImportEventsResponse counts the items imported and lists those skipped
// (Reason "contact_not_found": an import never creates a contact).
type ImportEventsResponse struct {
	Object   string               `json:"object"`
	Imported int                  `json:"imported"`
	Skipped  []ImportEventSkipped `json:"skipped"`
}

type ImportEventSkipped struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

type SendEventResponse struct {
	Object string `json:"object"`
	Event  string `json:"event"`
}

type EventSummary struct {
	Id        string            `json:"id"`
	Name      string            `json:"name"`
	Schema    map[string]string `json:"schema"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt *string           `json:"updated_at"`
}

type ListEventsResponse struct {
	Object  string         `json:"object"`
	HasMore bool           `json:"has_more"`
	Data    []EventSummary `json:"data"`
}

type Event struct {
	Object    string            `json:"object"`
	Id        string            `json:"id"`
	Name      string            `json:"name"`
	Schema    map[string]string `json:"schema"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt *string           `json:"updated_at"`
}

type EventsSvc interface {
	CreateWithContext(ctx context.Context, params *CreateEventRequest) (CreateEventResponse, error)
	Create(params *CreateEventRequest) (CreateEventResponse, error)
	GetWithContext(ctx context.Context, identifier string) (Event, error)
	Get(identifier string) (Event, error)
	ListWithContext(ctx context.Context) (ListEventsResponse, error)
	List() (ListEventsResponse, error)
	ListWithOptions(ctx context.Context, options *ListOptions) (ListEventsResponse, error)
	UpdateWithContext(ctx context.Context, identifier string, params *UpdateEventRequest) (UpdateEventResponse, error)
	Update(identifier string, params *UpdateEventRequest) (UpdateEventResponse, error)
	RemoveWithContext(ctx context.Context, identifier string) (DeleteEventResponse, error)
	Remove(identifier string) (DeleteEventResponse, error)
	SendWithContext(ctx context.Context, params *SendEventRequest) (SendEventResponse, error)
	Send(params *SendEventRequest) (SendEventResponse, error)
	ImportWithContext(ctx context.Context, params *ImportEventsRequest) (ImportEventsResponse, error)
	Import(params *ImportEventsRequest) (ImportEventsResponse, error)
}

type EventsSvcImpl struct {
	client *Client
}

// CreateWithContext creates a new Event definition
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) CreateWithContext(ctx context.Context, params *CreateEventRequest) (CreateEventResponse, error) {
	req, err := s.client.NewRequest(ctx, http.MethodPost, "events", params)
	if err != nil {
		return CreateEventResponse{}, ErrFailedToCreateEventCreateRequest
	}

	resp := new(CreateEventResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return CreateEventResponse{}, err
	}

	return *resp, nil
}

// Create creates a new Event definition
func (s *EventsSvcImpl) Create(params *CreateEventRequest) (CreateEventResponse, error) {
	return s.CreateWithContext(context.Background(), params)
}

// GetWithContext retrieves an Event by ID or name
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) GetWithContext(ctx context.Context, identifier string) (Event, error) {
	path := "events/" + identifier

	req, err := s.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return Event{}, ErrFailedToCreateEventGetRequest
	}

	resp := new(Event)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return Event{}, err
	}

	return *resp, nil
}

// Get retrieves an Event by ID or name
func (s *EventsSvcImpl) Get(identifier string) (Event, error) {
	return s.GetWithContext(context.Background(), identifier)
}

// ListWithOptions retrieves a list of Events with pagination options
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) ListWithOptions(ctx context.Context, options *ListOptions) (ListEventsResponse, error) {
	path := "events" + buildPaginationQuery(options)

	req, err := s.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return ListEventsResponse{}, ErrFailedToCreateEventListRequest
	}

	resp := new(ListEventsResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return ListEventsResponse{}, err
	}

	return *resp, nil
}

// ListWithContext retrieves a list of Events
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) ListWithContext(ctx context.Context) (ListEventsResponse, error) {
	return s.ListWithOptions(ctx, nil)
}

// List retrieves a list of Events
func (s *EventsSvcImpl) List() (ListEventsResponse, error) {
	return s.ListWithContext(context.Background())
}

// UpdateWithContext updates an Event's schema by ID or name
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) UpdateWithContext(ctx context.Context, identifier string, params *UpdateEventRequest) (UpdateEventResponse, error) {
	path := "events/" + identifier

	req, err := s.client.NewRequest(ctx, http.MethodPatch, path, params)
	if err != nil {
		return UpdateEventResponse{}, ErrFailedToCreateEventUpdateRequest
	}

	resp := new(UpdateEventResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return UpdateEventResponse{}, err
	}

	return *resp, nil
}

// Update updates an Event's schema by ID or name
func (s *EventsSvcImpl) Update(identifier string, params *UpdateEventRequest) (UpdateEventResponse, error) {
	return s.UpdateWithContext(context.Background(), identifier, params)
}

// RemoveWithContext deletes an Event by ID or name
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) RemoveWithContext(ctx context.Context, identifier string) (DeleteEventResponse, error) {
	path := "events/" + identifier

	req, err := s.client.NewRequest(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return DeleteEventResponse{}, ErrFailedToCreateEventRemoveRequest
	}

	resp := new(DeleteEventResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return DeleteEventResponse{}, err
	}

	return *resp, nil
}

// Remove deletes an Event by ID or name
func (s *EventsSvcImpl) Remove(identifier string) (DeleteEventResponse, error) {
	return s.RemoveWithContext(context.Background(), identifier)
}

// SendWithContext sends an Event to trigger automations
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) SendWithContext(ctx context.Context, params *SendEventRequest) (SendEventResponse, error) {
	req, err := s.client.NewRequest(ctx, http.MethodPost, "events/send", params)
	if err != nil {
		return SendEventResponse{}, ErrFailedToCreateEventSendRequest
	}

	resp := new(SendEventResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return SendEventResponse{}, err
	}

	return *resp, nil
}

// Send sends an Event to trigger automations
func (s *EventsSvcImpl) Send(params *SendEventRequest) (SendEventResponse, error) {
	return s.SendWithContext(context.Background(), params)
}

// ImportWithContext loads event history (last time, first time, count per
// contact and event) for segment rules. It starts no automation and creates
// no contact: items for unknown contacts are listed in Skipped. A malformed
// item fails the whole request. Admins only.
// https://developer.send.io/docs/api
func (s *EventsSvcImpl) ImportWithContext(ctx context.Context, params *ImportEventsRequest) (ImportEventsResponse, error) {
	if params == nil || len(params.Events) == 0 {
		return ImportEventsResponse{}, ErrEventImportEmpty
	}
	req, err := s.client.NewRequest(ctx, http.MethodPost, "events/import", params)
	if err != nil {
		return ImportEventsResponse{}, ErrFailedToCreateEventImportRequest
	}

	resp := new(ImportEventsResponse)
	_, err = s.client.Perform(req, resp)
	if err != nil {
		return ImportEventsResponse{}, err
	}

	return *resp, nil
}

// Import loads event history for segment rules.
func (s *EventsSvcImpl) Import(params *ImportEventsRequest) (ImportEventsResponse, error) {
	return s.ImportWithContext(context.Background(), params)
}
