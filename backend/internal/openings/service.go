package openings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"example.com/multicell/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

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

type prepareRequest struct {
	GID           string `json:"gid"`
	ApplicationID string `json:"applicationId"`
	OpeningID     string `json:"openingId"`
	HubUserID     string `json:"hubUserId"`
	HubCellID     string `json:"hubCellId"`
}

func New(db *pgxpool.Pool, config platform.Config, logger *slog.Logger) *Service {
	return &Service{db: db, config: config, logger: logger, client: &http.Client{Timeout: 5 * time.Second}}
}

func (s *Service) RegisterPortal(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/hub/apply-for-opening", s.apply)
	mux.HandleFunc("GET /api/hub/get-my-applications", s.myApplications)
	mux.HandleFunc("GET /api/org/get-all-applicants/{opening_id}", s.allApplicants)
}

func (s *Service) RegisterMesh(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/v1/applications/prepare", s.internal(s.prepare))
	mux.HandleFunc("POST /internal/v1/applications/commit", s.internal(s.commit))
	mux.HandleFunc("POST /internal/v1/applications/rollback", s.internal(s.rollback))
	mux.HandleFunc("POST /internal/v1/applications/get", s.internal(s.getApplications))
}

func (s *Service) StartRecovery(ctx context.Context) {
	s.recover(ctx)
	ticker := time.NewTicker(10 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.recover(ctx)
			}
		}
	}()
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
	if !decodeJSON(w, r, &input) || !validUUID(input.OpeningID) || input.OpeningCellID == "" {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "openingId and openingCellId are required"})
		return
	}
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
	gid := "app:" + applicationID
	digest := sha256.Sum256([]byte(hubUserID + "\x00" + openingID + "\x00" + openingCellID))
	command, err := s.db.Exec(r.Context(), `
		INSERT INTO application_transactions (gid, application_id, hub_user_id, opening_cell_id, request_digest)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (gid) DO NOTHING`, gid, applicationID, hubUserID, openingCellID, digest[:])
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	if command.RowsAffected() == 0 {
		var storedHub, storedCell string
		var storedDigest []byte
		var decision *string
		var completed *time.Time
		err = s.db.QueryRow(r.Context(), `SELECT hub_user_id, opening_cell_id, request_digest, decision, completed_at FROM application_transactions WHERE gid=$1`, gid).
			Scan(&storedHub, &storedCell, &storedDigest, &decision, &completed)
		if err != nil || storedHub != hubUserID || storedCell != openingCellID || !bytes.Equal(storedDigest, digest[:]) {
			platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "Idempotency-Key was already used for another request"})
			return
		}
		if decision != nil && *decision == "commit" {
			if completed == nil {
				if err := s.finishCommit(r.Context(), gid, openingCellID); err != nil {
					platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "commit is durable and recovery is pending", "applicationId": applicationID})
					return
				}
			}
			platform.WriteJSON(w, http.StatusOK, map[string]string{"applicationId": applicationID, "status": "committed"})
			return
		}
		if decision != nil && *decision == "abort" {
			platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "previous attempt was aborted; use a new Idempotency-Key"})
			return
		}
	}

	request := prepareRequest{GID: gid, ApplicationID: applicationID, OpeningID: openingID, HubUserID: hubUserID, HubCellID: s.config.CellID}
	status, err := s.remoteJSON(r.Context(), openingCellID, "/internal/v1/applications/prepare", request, nil)
	if err != nil || status != http.StatusOK {
		s.abort(r.Context(), gid, openingCellID)
		if status == http.StatusNotFound {
			platform.WriteJSON(w, status, map[string]string{"error": "open opening not found"})
		} else if status == http.StatusConflict {
			platform.WriteJSON(w, status, map[string]string{"error": "user has already applied or idempotency key conflicts"})
		} else {
			platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "opening cell unavailable; transaction will be aborted", "unreachableCells": []string{openingCellID}})
		}
		return
	}
	if err := s.prepareHome(r.Context(), gid, applicationID, hubUserID, openingCellID); err != nil {
		s.abort(r.Context(), gid, openingCellID)
		writeDatabaseError(w, err)
		return
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE application_transactions SET decision='commit' WHERE gid=$1 AND decision IS NULL`, gid); err != nil {
		// The outcome of a failed database call can be ambiguous. Never roll back
		// here: recovery will read the durable decision and choose exactly one path.
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "transaction decision is being recovered", "applicationId": applicationID})
		return
	}
	if err := s.finishCommit(r.Context(), gid, openingCellID); err != nil {
		platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "commit is durable and recovery is pending", "unreachableCells": []string{openingCellID}, "applicationId": applicationID})
		return
	}
	platform.WriteJSON(w, http.StatusCreated, map[string]string{"applicationId": applicationID, "status": "committed"})
}

func (s *Service) prepareHome(ctx context.Context, gid, applicationID, hubUserID, openingCellID string) error {
	connection, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer connection.Release()
	if prepared(ctx, connection.Conn(), gid) {
		return nil
	}
	if _, err = connection.Exec(ctx, "BEGIN"); err != nil {
		return err
	}
	if _, err = connection.Exec(ctx, `INSERT INTO remote_applications (application_id, hub_user_id, opening_cell_id) VALUES ($1,$2,$3)`, applicationID, hubUserID, openingCellID); err != nil {
		_, _ = connection.Exec(ctx, "ROLLBACK")
		return err
	}
	_, err = connection.Exec(ctx, "PREPARE TRANSACTION '"+gid+"'")
	return err
}

func (s *Service) abort(ctx context.Context, gid, openingCellID string) {
	_, _ = s.db.Exec(ctx, `UPDATE application_transactions SET decision='abort' WHERE gid=$1 AND decision IS NULL`, gid)
	var decision *string
	if err := s.db.QueryRow(ctx, `SELECT decision FROM application_transactions WHERE gid=$1`, gid).Scan(&decision); err != nil || decision == nil {
		return
	}
	if *decision == "commit" {
		_ = s.finishCommit(ctx, gid, openingCellID)
		return
	}
	_, _ = s.db.Exec(ctx, "ROLLBACK PREPARED '"+gid+"'")
	status, err := s.remoteJSON(ctx, openingCellID, "/internal/v1/applications/rollback", map[string]string{"gid": gid}, nil)
	if err == nil && status == http.StatusOK && !preparedPool(ctx, s.db, gid) {
		_, _ = s.db.Exec(ctx, `UPDATE application_transactions SET completed_at=now() WHERE gid=$1 AND decision='abort'`, gid)
	}
}

func (s *Service) finishCommit(ctx context.Context, gid, openingCellID string) error {
	status, err := s.remoteJSON(ctx, openingCellID, "/internal/v1/applications/commit", map[string]string{"gid": gid}, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("remote commit: status=%d: %w", status, err)
	}
	if preparedPool(ctx, s.db, gid) {
		if _, err := s.db.Exec(ctx, "COMMIT PREPARED '"+gid+"'"); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(ctx, `UPDATE application_transactions SET completed_at=now() WHERE gid=$1 AND decision='commit'`, gid)
	return err
}

func (s *Service) myApplications(w http.ResponseWriter, r *http.Request) {
	hubUserID, ok := s.authenticatedUser(w, r, "hub_users", "hub_user_id")
	if !ok {
		return
	}
	applications, err := queryApplications(r.Context(), s.db, `SELECT application_id, opening_id, hub_user_id, hub_cell_id, created_at FROM applications WHERE hub_user_id=$1 AND hub_cell_id=$2`, hubUserID, s.config.CellID)
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT application_id, opening_cell_id FROM remote_applications WHERE hub_user_id=$1`, hubUserID)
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
			var response struct {
				Applications []Application `json:"applications"`
			}
			status, callErr := s.remoteJSON(r.Context(), cell, "/internal/v1/applications/get", map[string]any{"applicationIds": ids[start:end]}, &response)
			if callErr != nil || status != http.StatusOK || len(response.Applications) != end-start {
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

func (s *Service) prepare(w http.ResponseWriter, r *http.Request) {
	var input prepareRequest
	if !decodeJSON(w, r, &input) || input.GID != "app:"+strings.ToLower(input.ApplicationID) || !validUUID(input.ApplicationID) || !validUUID(input.OpeningID) || !validUUID(input.HubUserID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid prepare request"})
		return
	}
	connection, err := s.db.Acquire(r.Context())
	if err != nil {
		writeDatabaseError(w, err)
		return
	}
	defer connection.Release()
	if prepared(r.Context(), connection.Conn(), input.GID) {
		platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "prepared"})
		return
	}
	var existingOpening, existingUser, existingCell string
	err = connection.QueryRow(r.Context(), `SELECT opening_id, hub_user_id, hub_cell_id FROM applications WHERE application_id=$1`, input.ApplicationID).Scan(&existingOpening, &existingUser, &existingCell)
	if err == nil {
		if existingOpening == input.OpeningID && existingUser == input.HubUserID && existingCell == input.HubCellID {
			platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "committed"})
		} else {
			platform.WriteJSON(w, http.StatusConflict, map[string]string{"error": "applicationId conflict"})
		}
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeDatabaseError(w, err)
		return
	}
	if _, err = connection.Exec(r.Context(), "BEGIN ISOLATION LEVEL SERIALIZABLE"); err != nil {
		writeDatabaseError(w, err)
		return
	}
	command, err := connection.Exec(r.Context(), `INSERT INTO applications (application_id, opening_id, hub_user_id, hub_cell_id) SELECT $1, opening_id, $2, $3 FROM openings WHERE opening_id=$4 AND status='open'`, input.ApplicationID, input.HubUserID, input.HubCellID, input.OpeningID)
	if err != nil || command.RowsAffected() != 1 {
		_, _ = connection.Exec(r.Context(), "ROLLBACK")
		if err != nil {
			writeDatabaseError(w, err)
		} else {
			platform.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "open opening not found"})
		}
		return
	}
	if _, err = connection.Exec(r.Context(), "PREPARE TRANSACTION '"+input.GID+"'"); err != nil {
		writeDatabaseError(w, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "prepared"})
}

func (s *Service) commit(w http.ResponseWriter, r *http.Request)   { s.resolvePrepared(w, r, true) }
func (s *Service) rollback(w http.ResponseWriter, r *http.Request) { s.resolvePrepared(w, r, false) }

func (s *Service) resolvePrepared(w http.ResponseWriter, r *http.Request, commit bool) {
	var input struct {
		GID string `json:"gid"`
	}
	if !decodeJSON(w, r, &input) || !validGID(input.GID) {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid gid"})
		return
	}
	if preparedPool(r.Context(), s.db, input.GID) {
		command := "ROLLBACK PREPARED '" + input.GID + "'"
		if commit {
			command = "COMMIT PREPARED '" + input.GID + "'"
		}
		if _, err := s.db.Exec(r.Context(), command); err != nil {
			writeDatabaseError(w, err)
			return
		}
	}
	platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "resolved"})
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
		return 0, fmt.Errorf("unknown cell %s", cellID)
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

func (s *Service) recover(ctx context.Context) {
	rows, err := s.db.Query(ctx, `
		SELECT gid, opening_cell_id, decision FROM application_transactions
		WHERE completed_at IS NULL AND (decision IS NOT NULL OR created_at < now() - interval '30 seconds')
		ORDER BY created_at LIMIT 100`)
	if err != nil {
		s.logger.Error("transaction recovery query failed", "error", err)
		return
	}
	type pending struct {
		gid, cell string
		decision  *string
	}
	var transactions []pending
	for rows.Next() {
		var item pending
		if rows.Scan(&item.gid, &item.cell, &item.decision) == nil {
			transactions = append(transactions, item)
		}
	}
	rows.Close()
	for _, transaction := range transactions {
		if transaction.decision == nil || *transaction.decision == "abort" {
			s.abort(ctx, transaction.gid, transaction.cell)
			continue
		}
		if err := s.finishCommit(ctx, transaction.gid, transaction.cell); err != nil {
			s.logger.Warn("distributed commit recovery pending", "gid", transaction.gid, "cell_id", transaction.cell, "error", err)
		}
	}
}

func queryApplications(ctx context.Context, db *pgxpool.Pool, query string, args ...any) ([]Application, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applications := []Application{}
	for rows.Next() {
		var a Application
		if err := rows.Scan(&a.ApplicationID, &a.OpeningID, &a.HubUserID, &a.HubCellID, &a.CreatedAt); err != nil {
			return nil, err
		}
		applications = append(applications, a)
	}
	return applications, rows.Err()
}

func prepared(ctx context.Context, connection *pgx.Conn, gid string) bool {
	var exists bool
	return connection.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE gid=$1 AND database=current_database())`, gid).Scan(&exists) == nil && exists
}

func preparedPool(ctx context.Context, db *pgxpool.Pool, gid string) bool {
	var exists bool
	return db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE gid=$1 AND database=current_database())`, gid).Scan(&exists) == nil && exists
}

func validUUID(value string) bool { return uuidPattern.MatchString(strings.TrimSpace(value)) }
func validGID(value string) bool {
	return strings.HasPrefix(value, "app:") && validUUID(strings.TrimPrefix(value, "app:"))
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		platform.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	return true
}

func writeDatabaseError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if strings.Contains(err.Error(), "duplicate key") {
		status = http.StatusConflict
	}
	platform.WriteJSON(w, status, map[string]string{"error": "database operation failed"})
}
