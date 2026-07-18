package openings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"example.com/multicell/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	uuidPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	cellIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

type Service struct {
	db     *pgxpool.Pool
	config platform.Config
	client *http.Client
	logger *slog.Logger
}

type Application struct {
	ApplicationID string    `json:"applicationId"`
	OpeningID     string    `json:"openingId"`
	HubUserID     string    `json:"hubUserId"`
	HubCellID     string    `json:"hubCellId"`
	CreatedAt     time.Time `json:"createdAt"`
}

type createRequest struct {
	ApplicationID string `json:"applicationId"`
	OpeningID     string `json:"openingId"`
	HubUserID     string `json:"hubUserId"`
	HubCellID     string `json:"hubCellId"`
}

type applicationEvent struct {
	EventID       string `json:"eventId"`
	ApplicationID string `json:"applicationId"`
	OpeningID     string `json:"openingId"`
	HubUserID     string `json:"hubUserId"`
	OpeningCellID string `json:"openingCellId"`
}

func New(db *pgxpool.Pool, config platform.Config, logger *slog.Logger) *Service {
	return &Service{db: db, config: config, logger: logger, client: &http.Client{Timeout: 5 * time.Second}}
}

func (s *Service) RegisterPortal(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/hub/apply-for-opening", s.apply)
	mux.HandleFunc("GET /api/hub/get-my-applications", s.myApplications)
	mux.HandleFunc("GET /api/hub/get-my-application/{application_id}", s.myApplication)
	mux.HandleFunc("GET /api/org/get-all-applicants/{opening_id}", s.allApplicants)
}

func (s *Service) RegisterMesh(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/v1/applications/create", s.internal(s.create))
	mux.HandleFunc("POST /internal/v1/applications/index", s.internal(s.indexApplication))
	mux.HandleFunc("POST /internal/v1/applications/get", s.internal(s.getApplications))
}

func (s *Service) StartPendingRecovery(ctx context.Context) {
	go s.runEvery(ctx, s.recoverPending)
}

func (s *Service) StartOutboxDelivery(ctx context.Context) {
	go s.runEvery(ctx, s.deliverOutbox)
}

func (s *Service) runEvery(ctx context.Context, operation func(context.Context)) {
	operation(ctx)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			operation(ctx)
		}
	}
}

func (s *Service) apply(w http.ResponseWriter, r *http.Request) {
	hubUserID, ok := s.authenticatedUser(w, r, "hub_users", "hub_user_id")
	if !ok {
		return
	}
	var input struct {
		OpeningID     string `json:"openingId"`
		OpeningCellID string `json:"openingCellId"`
	}
	if !decodeJSON(w, r, &input) || !validUUID(input.OpeningID) || !validCellID(input.OpeningCellID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "openingId and openingCellId are required"})
		return
	}
	input.OpeningID = strings.ToLower(strings.TrimSpace(input.OpeningID))
	input.OpeningCellID = strings.TrimSpace(input.OpeningCellID)
	applicationID := strings.ToLower(strings.TrimSpace(r.Header.Get("Idempotency-Key")))
	if !validUUID(applicationID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "Idempotency-Key must be a UUID"})
		return
	}
	if input.OpeningCellID == s.config.CellID {
		s.applyLocal(w, r, applicationID, input.OpeningID, hubUserID)
		return
	}
	if _, found := s.config.CellRoutes[input.OpeningCellID]; !found {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown openingCellId"})
		return
	}
	s.applyRemote(w, r, applicationID, input.OpeningID, input.OpeningCellID, hubUserID)
}

func (s *Service) applyLocal(w http.ResponseWriter, r *http.Request, applicationID, openingID, hubUserID string) {
	var application Application
	err := s.db.QueryRow(r.Context(), `
		INSERT INTO applications (application_id, opening_id, hub_user_id, hub_cell_id)
		SELECT $1, opening_id, $2, $3 FROM openings
		WHERE opening_id = $4 AND status = 'open'
		ON CONFLICT (application_id) DO UPDATE SET application_id = EXCLUDED.application_id
		RETURNING application_id, opening_id, hub_user_id, hub_cell_id, created_at`,
		applicationID, hubUserID, s.config.CellID, openingID).Scan(
		&application.ApplicationID, &application.OpeningID, &application.HubUserID, &application.HubCellID, &application.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		platform.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "open opening not found"})
		return
	}
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	if application.OpeningID != openingID || application.HubUserID != hubUserID {
		platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Idempotency-Key was already used for another request"})
		return
	}
	platform.WriteJSON(w, http.StatusOK, application)
}

func (s *Service) applyRemote(w http.ResponseWriter, r *http.Request, applicationID, openingID, openingCellID, hubUserID string) {
	digest := requestDigest(hubUserID, openingID, openingCellID)
	command, err := s.db.Exec(r.Context(), `
		INSERT INTO remote_applications
			(application_id, hub_user_id, opening_cell_id, opening_id, request_digest, status)
		VALUES ($1, $2, $3, $4, $5, 'pending')
		ON CONFLICT (application_id) DO NOTHING`, applicationID, hubUserID, openingCellID, openingID, digest)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}

	if command.RowsAffected() == 0 {
		var storedHub, storedCell, status string
		var storedOpening *string
		var storedDigest []byte
		var rejectionStatus *int
		err = s.db.QueryRow(r.Context(), `
			SELECT hub_user_id, opening_cell_id, opening_id, request_digest, status, rejection_status
			FROM remote_applications WHERE application_id=$1`, applicationID).
			Scan(&storedHub, &storedCell, &storedOpening, &storedDigest, &status, &rejectionStatus)
		if err != nil || storedHub != hubUserID || storedCell != openingCellID ||
			(storedOpening != nil && *storedOpening != openingID) ||
			(storedDigest != nil && !bytes.Equal(storedDigest, digest)) {
			platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Idempotency-Key was already used for another request"})
			return
		}
		if status == "confirmed" && storedDigest != nil {
			platform.WriteJSON(w, http.StatusOK, map[string]string{"applicationId": applicationID, "status": "created"})
			return
		}
		if status == "rejected" {
			responseStatus := http.StatusConflict
			if rejectionStatus != nil && (*rejectionStatus == http.StatusNotFound || *rejectionStatus == http.StatusConflict) {
				responseStatus = *rejectionStatus
			}
			platform.WriteJSON(w, responseStatus, map[string]string{"error": "previous attempt was rejected; use a new Idempotency-Key"})
			return
		}
	}

	request := createRequest{ApplicationID: applicationID, OpeningID: openingID, HubUserID: hubUserID, HubCellID: s.config.CellID}
	status, callErr := s.remoteJSON(r.Context(), openingCellID, "/internal/v1/applications/create", request, nil)
	if callErr != nil || (status != http.StatusOK && status != http.StatusCreated) {
		s.recordRemoteResult(r.Context(), applicationID, digest, status)
		if status == http.StatusNotFound {
			platform.WriteJSON(w, status, map[string]string{"error": "open opening not found"})
		} else if status == http.StatusConflict {
			platform.WriteJSON(w, status, map[string]string{"error": "user has already applied or idempotency key conflicts"})
		} else {
			platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "application outcome is pending; retry with the same Idempotency-Key", "applicationId": applicationID,
				"unreachableCells": []string{openingCellID},
			})
		}
		return
	}
	if err := s.confirmRemote(r.Context(), applicationID, openingID, digest); err != nil {
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "application was created and its home-cell index is being recovered", "applicationId": applicationID,
		})
		return
	}
	platform.WriteJSON(w, http.StatusCreated, map[string]string{"applicationId": applicationID, "status": "created"})
}

func (s *Service) recordRemoteResult(ctx context.Context, applicationID string, digest []byte, status int) {
	if status == http.StatusNotFound || status == http.StatusConflict {
		_, _ = s.db.Exec(ctx, `
			UPDATE remote_applications
			SET status='rejected', rejection_status=$3, updated_at=now()
			WHERE application_id=$1 AND request_digest=$2 AND status='pending'`, applicationID, digest, status)
		return
	}
	_, _ = s.db.Exec(ctx, `UPDATE remote_applications SET updated_at=now() WHERE application_id=$1 AND status='pending'`, applicationID)
}

func (s *Service) confirmRemote(ctx context.Context, applicationID, openingID string, digest []byte) error {
	command, err := s.db.Exec(ctx, `
		UPDATE remote_applications
		SET opening_id=$2, request_digest=$3, status='confirmed', rejection_status=NULL, updated_at=now()
		WHERE application_id=$1 AND (request_digest IS NULL OR request_digest=$3)`, applicationID, openingID, digest)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return errors.New("home-cell application state does not match confirmation")
	}
	return nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var input createRequest
	if !decodeJSON(w, r, &input) || !validUUID(input.ApplicationID) || !validUUID(input.OpeningID) ||
		!validUUID(input.HubUserID) || !validCellID(input.HubCellID) || input.HubCellID == s.config.CellID {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid create request"})
		return
	}
	input.ApplicationID = strings.ToLower(strings.TrimSpace(input.ApplicationID))
	input.OpeningID = strings.ToLower(strings.TrimSpace(input.OpeningID))
	input.HubUserID = strings.ToLower(strings.TrimSpace(input.HubUserID))
	input.HubCellID = strings.TrimSpace(input.HubCellID)
	if _, ok := s.config.CellRoutes[input.HubCellID]; !ok {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown hubCellId"})
		return
	}

	tx, err := s.db.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	defer tx.Rollback(r.Context())

	var application Application
	created := true
	err = tx.QueryRow(r.Context(), `
		INSERT INTO applications (application_id, opening_id, hub_user_id, hub_cell_id)
		SELECT $1, opening_id, $2, $3 FROM openings WHERE opening_id=$4 AND status='open'
		ON CONFLICT (application_id) DO NOTHING
		RETURNING application_id, opening_id, hub_user_id, hub_cell_id, created_at`,
		input.ApplicationID, input.HubUserID, input.HubCellID, input.OpeningID).Scan(
		&application.ApplicationID, &application.OpeningID, &application.HubUserID, &application.HubCellID, &application.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		created = false
		err = tx.QueryRow(r.Context(), `
			SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at
			FROM applications WHERE application_id=$1`, input.ApplicationID).Scan(
			&application.ApplicationID, &application.OpeningID, &application.HubUserID, &application.HubCellID, &application.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			platform.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "open opening not found"})
			return
		}
	}
	if err != nil {
		if uniqueViolation(err) {
			platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "user has already applied"})
		} else {
			writeDatabaseError(w, err)
		}
		return
	}
	if application.OpeningID != input.OpeningID || application.HubUserID != input.HubUserID || application.HubCellID != input.HubCellID {
		platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "applicationId conflict"})
		return
	}
	if _, err = tx.Exec(r.Context(), `
		INSERT INTO application_outbox (application_id, opening_id, hub_user_id, hub_cell_id)
		VALUES ($1,$2,$3,$4) ON CONFLICT (application_id) DO NOTHING`,
		input.ApplicationID, input.OpeningID, input.HubUserID, input.HubCellID); err != nil {
		writeDatabaseError(w, err)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		writeDatabaseError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	platform.WriteJSON(w, status, application)
}

func (s *Service) indexApplication(w http.ResponseWriter, r *http.Request) {
	var event applicationEvent
	if !decodeJSON(w, r, &event) || !validUUID(event.EventID) || !validUUID(event.ApplicationID) ||
		!validUUID(event.OpeningID) || !validUUID(event.HubUserID) || !validCellID(event.OpeningCellID) ||
		event.OpeningCellID == s.config.CellID {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid application event"})
		return
	}
	event.EventID = strings.ToLower(strings.TrimSpace(event.EventID))
	event.ApplicationID = strings.ToLower(strings.TrimSpace(event.ApplicationID))
	event.OpeningID = strings.ToLower(strings.TrimSpace(event.OpeningID))
	event.HubUserID = strings.ToLower(strings.TrimSpace(event.HubUserID))
	event.OpeningCellID = strings.TrimSpace(event.OpeningCellID)
	if _, ok := s.config.CellRoutes[event.OpeningCellID]; !ok {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown openingCellId"})
		return
	}
	digest := requestDigest(event.HubUserID, event.OpeningID, event.OpeningCellID)
	var indexedStatus string
	err := s.db.QueryRow(r.Context(), `
		INSERT INTO remote_applications
			(application_id, hub_user_id, opening_cell_id, opening_id, request_digest, status)
		VALUES ($1,$2,$3,$4,$5,'confirmed')
		ON CONFLICT (application_id) DO UPDATE SET
			opening_id=EXCLUDED.opening_id,
			request_digest=EXCLUDED.request_digest,
			status='confirmed', rejection_status=NULL, updated_at=now()
		WHERE remote_applications.hub_user_id=EXCLUDED.hub_user_id
			AND remote_applications.opening_cell_id=EXCLUDED.opening_cell_id
			AND (remote_applications.opening_id IS NULL OR remote_applications.opening_id=EXCLUDED.opening_id)
			AND (remote_applications.request_digest IS NULL OR remote_applications.request_digest=EXCLUDED.request_digest)
		RETURNING status`, event.ApplicationID, event.HubUserID, event.OpeningCellID, event.OpeningID, digest).Scan(&indexedStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "application event conflicts with home-cell state"})
		return
	}
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]string{"eventId": event.EventID, "status": indexedStatus})
}

func (s *Service) recoverPending(ctx context.Context) {
	rows, err := s.db.Query(ctx, `
		SELECT application_id, opening_id, hub_user_id, opening_cell_id, request_digest
		FROM remote_applications
		WHERE status='pending' AND updated_at < now() - interval '5 seconds'
		ORDER BY updated_at LIMIT 100`)
	if err != nil {
		s.logger.Error("pending application recovery query failed", "error", err)
		return
	}
	type pendingApplication struct {
		applicationID, openingID, hubUserID, openingCellID string
		digest                                             []byte
	}
	var pending []pendingApplication
	for rows.Next() {
		var item pendingApplication
		if rows.Scan(&item.applicationID, &item.openingID, &item.hubUserID, &item.openingCellID, &item.digest) == nil {
			pending = append(pending, item)
		}
	}
	rows.Close()
	for _, item := range pending {
		request := createRequest{ApplicationID: item.applicationID, OpeningID: item.openingID, HubUserID: item.hubUserID, HubCellID: s.config.CellID}
		status, callErr := s.remoteJSON(ctx, item.openingCellID, "/internal/v1/applications/create", request, nil)
		if callErr == nil && (status == http.StatusOK || status == http.StatusCreated) {
			if err := s.confirmRemote(ctx, item.applicationID, item.openingID, item.digest); err != nil {
				s.logger.Warn("pending application confirmation failed", "application_id", item.applicationID, "error", err)
			}
			continue
		}
		s.recordRemoteResult(ctx, item.applicationID, item.digest, status)
	}
}

func (s *Service) deliverOutbox(ctx context.Context) {
	rows, err := s.db.Query(ctx, `
		SELECT event_id, application_id, opening_id, hub_user_id, hub_cell_id
		FROM application_outbox WHERE delivered_at IS NULL
		ORDER BY created_at LIMIT 100`)
	if err != nil {
		s.logger.Error("application outbox query failed", "error", err)
		return
	}
	type outboxItem struct {
		event           applicationEvent
		destinationCell string
	}
	var events []outboxItem
	for rows.Next() {
		var item outboxItem
		if rows.Scan(&item.event.EventID, &item.event.ApplicationID, &item.event.OpeningID, &item.event.HubUserID, &item.destinationCell) == nil {
			item.event.OpeningCellID = s.config.CellID
			events = append(events, item)
		}
	}
	rows.Close()
	for _, item := range events {
		_, _ = s.db.Exec(ctx, `UPDATE application_outbox SET attempted_at=now(), attempts=attempts+1 WHERE event_id=$1`, item.event.EventID)
		status, callErr := s.remoteJSON(ctx, item.destinationCell, "/internal/v1/applications/index", item.event, nil)
		if callErr != nil || status != http.StatusOK {
			s.logger.Warn("application outbox delivery pending", "event_id", item.event.EventID, "status", status, "error", callErr)
			continue
		}
		if _, err := s.db.Exec(ctx, `UPDATE application_outbox SET delivered_at=now() WHERE event_id=$1`, item.event.EventID); err != nil {
			s.logger.Warn("application outbox acknowledgement failed", "event_id", item.event.EventID, "error", err)
		}
	}
}

func (s *Service) myApplication(w http.ResponseWriter, r *http.Request) {
	hubUserID, ok := s.authenticatedUser(w, r, "hub_users", "hub_user_id")
	if !ok {
		return
	}
	applicationID := r.PathValue("application_id")
	if !validUUID(applicationID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid application_id"})
		return
	}
	applicationID = strings.ToLower(strings.TrimSpace(applicationID))
	applications, err := queryApplications(r.Context(), s.db, `
		SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at
		FROM applications WHERE application_id=$1 AND hub_user_id=$2 AND hub_cell_id=$3`, applicationID, hubUserID, s.config.CellID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	if len(applications) == 1 {
		platform.WriteJSON(w, http.StatusOK, applications[0])
		return
	}
	var cell, status string
	err = s.db.QueryRow(r.Context(), `
		SELECT opening_cell_id, status FROM remote_applications
		WHERE application_id=$1 AND hub_user_id=$2`, applicationID, hubUserID).Scan(&cell, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		platform.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "application not found"})
		return
	}
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	if status == "pending" {
		platform.WriteJSON(w, http.StatusAccepted, map[string]string{"applicationId": applicationID, "status": "pending"})
		return
	}
	if status == "rejected" {
		platform.WriteJSON(w, http.StatusConflict, map[string]string{"applicationId": applicationID, "status": "rejected"})
		return
	}
	var response struct {
		Applications []Application `json:"applications"`
	}
	remoteStatus, callErr := s.remoteJSON(r.Context(), cell, "/internal/v1/applications/get", map[string]any{"applicationIds": []string{applicationID}}, &response)
	if callErr != nil || remoteStatus != http.StatusOK || !validApplicationBatch(response.Applications, []string{applicationID}, hubUserID, s.config.CellID) {
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "opening cell unavailable", "unreachableCells": []string{cell}})
		return
	}
	platform.WriteJSON(w, http.StatusOK, response.Applications[0])
}

func (s *Service) myApplications(w http.ResponseWriter, r *http.Request) {
	hubUserID, ok := s.authenticatedUser(w, r, "hub_users", "hub_user_id")
	if !ok {
		return
	}
	var pendingIDs []string
	rows, err := s.db.Query(r.Context(), `SELECT application_id FROM remote_applications WHERE hub_user_id=$1 AND status='pending' ORDER BY created_at`, hubUserID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			pendingIDs = append(pendingIDs, id)
		}
	}
	rows.Close()
	if len(pendingIDs) > 0 {
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "application outcomes are pending", "pendingApplicationIds": pendingIDs})
		return
	}

	applications, err := queryApplications(r.Context(), s.db, `SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at FROM applications WHERE hub_user_id=$1 AND hub_cell_id=$2`, hubUserID, s.config.CellID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	rows, err = s.db.Query(r.Context(), `SELECT application_id, opening_cell_id FROM remote_applications WHERE hub_user_id=$1 AND status='confirmed'`, hubUserID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	defer rows.Close()
	byCell := map[string][]string{}
	for rows.Next() {
		var id, cell string
		if err := rows.Scan(&id, &cell); err != nil {
			writeDatabaseError(w, err)
			return
		}
		byCell[cell] = append(byCell[cell], id)
	}
	if err := rows.Err(); err != nil {
		writeDatabaseError(w, err)
		return
	}
	var unavailable []string
	for cell, ids := range byCell {
		cellOK := true
		for start := 0; start < len(ids); start += 500 {
			end := min(start+500, len(ids))
			batch := ids[start:end]
			var response struct {
				Applications []Application `json:"applications"`
			}
			status, callErr := s.remoteJSON(r.Context(), cell, "/internal/v1/applications/get", map[string]any{"applicationIds": batch}, &response)
			if callErr != nil || status != http.StatusOK || !validApplicationBatch(response.Applications, batch, hubUserID, s.config.CellID) {
				cellOK = false
				break
			}
			applications = append(applications, response.Applications...)
		}
		if !cellOK {
			unavailable = append(unavailable, cell)
		}
	}
	if len(unavailable) > 0 {
		sort.Strings(unavailable)
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "complete result cannot be produced", "unreachableCells": unavailable})
		return
	}
	sort.Slice(applications, func(i, j int) bool { return applications[i].CreatedAt.After(applications[j].CreatedAt) })
	platform.WriteJSON(w, http.StatusOK, map[string]any{"applications": applications})
}

func validApplicationBatch(applications []Application, requestedIDs []string, hubUserID, hubCellID string) bool {
	if len(applications) != len(requestedIDs) {
		return false
	}
	expected := make(map[string]struct{}, len(requestedIDs))
	for _, id := range requestedIDs {
		expected[id] = struct{}{}
	}
	for _, application := range applications {
		if application.HubUserID != hubUserID || application.HubCellID != hubCellID {
			return false
		}
		if _, ok := expected[application.ApplicationID]; !ok {
			return false
		}
		delete(expected, application.ApplicationID)
	}
	return len(expected) == 0
}

func (s *Service) allApplicants(w http.ResponseWriter, r *http.Request) {
	orgUserID, ok := s.authenticatedUser(w, r, "org_users", "org_user_id")
	if !ok {
		return
	}
	openingID := r.PathValue("opening_id")
	if !validUUID(openingID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid opening_id"})
		return
	}
	var authorized bool
	err := s.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM openings o JOIN org_users u ON u.org_id=o.org_id WHERE o.opening_id=$1 AND u.org_user_id=$2)`, openingID, orgUserID).Scan(&authorized)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	if !authorized {
		platform.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "opening not found"})
		return
	}
	applications, err := queryApplications(r.Context(), s.db, `SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at FROM applications WHERE opening_id=$1 ORDER BY created_at DESC`, openingID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"applications": applications})
}

func (s *Service) authenticatedUser(w http.ResponseWriter, r *http.Request, table, column string) (string, bool) {
	username, password, ok := r.BasicAuth()
	if !ok || !validUUID(username) || subtle.ConstantTimeCompare([]byte(username), []byte(password)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="cell"`)
		platform.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return "", false
	}
	var exists bool
	err := s.db.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+column+"=$1)", username).Scan(&exists)
	if err != nil || !exists {
		platform.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return "", false
	}
	return strings.ToLower(username), true
}

func (s *Service) internal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		expected := "Bearer " + s.config.MeshSharedSecret
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(expected)) != 1 {
			platform.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid cell credential"})
			return
		}
		next(w, r)
	}
}

func (s *Service) getApplications(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ApplicationIDs []string `json:"applicationIds"`
	}
	if !decodeJSON(w, r, &input) || len(input.ApplicationIDs) > 500 {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid applicationIds"})
		return
	}
	for _, id := range input.ApplicationIDs {
		if !validUUID(id) {
			platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid applicationId"})
			return
		}
	}
	for index := range input.ApplicationIDs {
		input.ApplicationIDs[index] = strings.ToLower(strings.TrimSpace(input.ApplicationIDs[index]))
	}
	applications, err := queryApplications(r.Context(), s.db, `SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at FROM applications WHERE application_id=ANY($1::uuid[])`, input.ApplicationIDs)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"applications": applications})
}

func (s *Service) remoteJSON(ctx context.Context, cellID, path string, input, output any) (int, error) {
	baseURL, ok := s.config.CellRoutes[cellID]
	if !ok {
		return 0, errors.New("unknown cell route")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+s.config.MeshSharedSecret)
	response, err := s.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if output != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
		err = json.NewDecoder(response.Body).Decode(output)
	}
	return response.StatusCode, err
}

func queryApplications(ctx context.Context, db *pgxpool.Pool, query string, args ...any) ([]Application, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applications := []Application{}
	for rows.Next() {
		var application Application
		if err := rows.Scan(&application.ApplicationID, &application.OpeningID, &application.HubUserID, &application.HubCellID, &application.CreatedAt); err != nil {
			return nil, err
		}
		applications = append(applications, application)
	}
	return applications, rows.Err()
}

func requestDigest(hubUserID, openingID, openingCellID string) []byte {
	digest := sha256.Sum256([]byte(hubUserID + "\x00" + openingID + "\x00" + openingCellID))
	return digest[:]
}

func validUUID(value string) bool   { return uuidPattern.MatchString(strings.TrimSpace(value)) }
func validCellID(value string) bool { return cellIDPattern.MatchString(strings.TrimSpace(value)) }

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	return true
}

func uniqueViolation(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == "23505"
}

func writeDatabaseError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if uniqueViolation(err) {
		status = http.StatusConflict
	}
	platform.WriteJSON(w, status, map[string]string{"error": "database operation failed"})
}
