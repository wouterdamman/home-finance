package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// ── Kids savings ─────────────────────────────────────────────────

func (s *Server) handleListKids(w http.ResponseWriter, r *http.Request) {
	type row struct {
		ID                   int64   `json:"id"`
		Name                 string  `json:"name"`
		SortOrder            int     `json:"sortOrder"`
		ArchivedAt           *string `json:"archivedAt,omitempty"`
		ReportedBalanceCents *int64  `json:"reportedBalanceCents,omitempty"`
		ReportedBalanceDate  *string `json:"reportedBalanceDate,omitempty"`
	}
	// Archived kids are left out unless asked for: every picker wants the
	// active ones, only the settings tab manages the archived ones too.
	includeArchived := r.URL.Query().Get("includeArchived") == "true"
	rows, err := s.pool.Query(r.Context(), `SELECT id,name,sort_order,archived_at,reported_balance_cents,reported_balance_date FROM kids WHERE $1 OR archived_at IS NULL ORDER BY sort_order,id`, includeArchived)
	if err != nil {
		dbError(w, "listKids", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var aa *time.Time
		var rbd *time.Time
		if err := rows.Scan(&ro.ID, &ro.Name, &ro.SortOrder, &aa, &ro.ReportedBalanceCents, &rbd); err != nil {
			dbError(w, "listKids.scan", err)
			return
		}
		if aa != nil {
			ts := aa.Format(time.RFC3339)
			ro.ArchivedAt = &ts
		}
		if rbd != nil {
			ds := rbd.Format("2006-01-02")
			ro.ReportedBalanceDate = &ds
		}
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "listKids", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

type kidBalanceRow struct {
	KidID                int64   `json:"kidId"`
	Name                 string  `json:"name"`
	OursCents            int64   `json:"oursCents"`
	TheirsCents          int64   `json:"theirsCents"`
	TotalCents           int64   `json:"totalCents"`
	ReportedBalanceCents *int64  `json:"reportedBalanceCents,omitempty"`
	ReportedBalanceDate  *string `json:"reportedBalanceDate,omitempty"`
}

// kidNameTaken reports whether another active kid already has this name. The
// importer and the integrations API both find a kid by name, so two active
// kids sharing one would make those lookups ambiguous.
func (s *Server) kidNameTaken(ctx context.Context, name string, exceptID int64) (bool, error) {
	var taken bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM kids WHERE lower(name)=lower($1) AND archived_at IS NULL AND id<>$2)`,
		name, exceptID).Scan(&taken)
	return taken, err
}

func (s *Server) handleCreateKid(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string `json:"name"`
		SortOrder int    `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	taken, err := s.kidNameTaken(r.Context(), name, 0)
	if err != nil {
		dbError(w, "createKid.name", err)
		return
	}
	if taken {
		Error(w, http.StatusConflict, "name_taken", "another kid already has this name")
		return
	}
	var id int64
	if err := s.pool.QueryRow(r.Context(),
		`INSERT INTO kids (name,sort_order) VALUES ($1,$2) RETURNING id`, name, body.SortOrder).Scan(&id); err != nil {
		mapDBError(w, "createKid", err)
		return
	}
	s.auditLog(r.Context(), "kid.create", "kid", id, map[string]any{"name": name})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "sortOrder": body.SortOrder})
}

func (s *Server) handleUpdateKid(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Name      string `json:"name"`
		SortOrder int    `json:"sortOrder"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	name, ok := requireName(w, body.Name)
	if !ok {
		return
	}
	taken, err := s.kidNameTaken(r.Context(), name, id)
	if err != nil {
		dbError(w, "updateKid.name", err)
		return
	}
	if taken {
		Error(w, http.StatusConflict, "name_taken", "another kid already has this name")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE kids SET name=$2,sort_order=$3 WHERE id=$1`, id, name, body.SortOrder)
	if err != nil {
		mapDBError(w, "updateKid", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "kid not found")
		return
	}
	s.auditLog(r.Context(), "kid.update", "kid", id, map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

// handleArchiveKid toggles a kid between active and archived, like the other
// master data.
func (s *Server) handleArchiveKid(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		dbError(w, "archiveKid.begin", err)
		return
	}
	defer tx.Rollback(ctx)

	var name string
	var archivedAt *time.Time
	if err := tx.QueryRow(ctx, `UPDATE kids SET archived_at=CASE WHEN archived_at IS NULL THEN now() ELSE NULL END WHERE id=$1 RETURNING name, archived_at`, id).Scan(&name, &archivedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "kid not found")
			return
		}
		dbError(w, "archiveKid", err)
		return
	}
	if archivedAt != nil {
		// The balance screens leave archived kids out, so money still on
		// either sub-account would drop out of sight. Checked per owner: a
		// positive "theirs" must not hide behind a negative "ours".
		var nonZero bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM kid_savings_ledger WHERE kid_id=$1 GROUP BY owner HAVING SUM(amount_cents) <> 0)`,
			id).Scan(&nonZero); err != nil {
			dbError(w, "archiveKid.balance", err)
			return
		}
		if nonZero {
			Error(w, http.StatusConflict, "kid_not_empty", "this kid's savings still have a balance; bring it to zero before archiving")
			return
		}
	} else {
		// Coming back from the archive must not create a second active kid
		// with a name that was handed out in the meantime.
		var taken bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM kids WHERE lower(name)=lower($1) AND archived_at IS NULL AND id<>$2)`,
			name, id).Scan(&taken); err != nil {
			dbError(w, "archiveKid.name", err)
			return
		}
		if taken {
			Error(w, http.StatusConflict, "name_taken", "another kid already has this name; rename one of them first")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "archiveKid.commit", err)
		return
	}
	s.auditLog(ctx, archiveAction("kid", archivedAt), "kid", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// queryKidBalances is shared by the session API and the integration API so
// both always agree on what a kid's balance is.
func (s *Server) queryKidBalances(ctx context.Context) ([]kidBalanceRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT k.id, k.name,
		       COALESCE(SUM(l.amount_cents) FILTER (WHERE l.owner = 'ours'), 0)::BIGINT AS ours_cents,
		       COALESCE(SUM(l.amount_cents) FILTER (WHERE l.owner = 'theirs'), 0)::BIGINT AS theirs_cents,
		       COALESCE(SUM(l.amount_cents), 0)::BIGINT AS total_cents,
		       k.reported_balance_cents, k.reported_balance_date
		FROM kids k
		LEFT JOIN kid_savings_ledger l ON l.kid_id = k.id
		WHERE k.archived_at IS NULL
		GROUP BY k.id, k.name, k.sort_order, k.reported_balance_cents, k.reported_balance_date
		ORDER BY k.sort_order, k.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]kidBalanceRow, 0)
	for rows.Next() {
		var ro kidBalanceRow
		var rbd *time.Time
		if err := rows.Scan(&ro.KidID, &ro.Name, &ro.OursCents, &ro.TheirsCents, &ro.TotalCents, &ro.ReportedBalanceCents, &rbd); err != nil {
			return nil, err
		}
		if rbd != nil {
			ds := rbd.Format("2006-01-02")
			ro.ReportedBalanceDate = &ds
		}
		out = append(out, ro)
	}
	return out, rows.Err()
}

func (s *Server) handleGetKidBalances(w http.ResponseWriter, r *http.Request) {
	out, err := s.queryKidBalances(r.Context())
	if err != nil {
		dbError(w, "getKidBalances", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateKidReportedBalance(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		ReportedBalanceCents *int64  `json:"reportedBalanceCents"`
		ReportedBalanceDate  *string `json:"reportedBalanceDate"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	if body.ReportedBalanceCents != nil {
		if err := validateSignedAmountCents(*body.ReportedBalanceCents); err != nil {
			Error(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if body.ReportedBalanceDate == nil {
			Error(w, http.StatusBadRequest, "bad_request", "reportedBalanceDate is required when reportedBalanceCents is set")
			return
		}
	} else {
		body.ReportedBalanceDate = nil
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE kids SET reported_balance_cents=$2, reported_balance_date=$3 WHERE id=$1`, id, body.ReportedBalanceCents, body.ReportedBalanceDate)
	if err != nil {
		mapDBError(w, "updateKidReportedBalance", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "kid not found")
		return
	}
	s.auditLog(r.Context(), "kid.reported_balance.update", "kid", id, map[string]any{"reportedBalanceCents": body.ReportedBalanceCents, "reportedBalanceDate": body.ReportedBalanceDate})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetKidLedger(w http.ResponseWriter, r *http.Request) {
	kidID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	type row struct {
		ID                 int64  `json:"id"`
		KidID              int64  `json:"kidId"`
		Owner              string `json:"owner"`
		EntryType          string `json:"entryType"`
		AmountCents        int64  `json:"amountCents"`
		RunningOursCents   int64  `json:"runningOursCents"`
		RunningTheirsCents int64  `json:"runningTheirsCents"`
		Description        string `json:"description"`
		EntryDate          string `json:"entryDate"`
		// BookedPeriod is the month a kid withdrawal is booked into; null for every
		// other entry (only withdrawals carry a period_id).
		BookedPeriod *bookedPeriodRef `json:"bookedPeriod"`
		// TransactionID is set on a deposit booked from a paid transaction; such
		// rows cannot be edited here, and Link points at that transaction's month and tab.
		TransactionID *int64      `json:"transactionId"`
		Link          *ledgerLink `json:"link"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT l.id, l.kid_id, l.owner, l.entry_type, l.amount_cents,
		  SUM(l.amount_cents) FILTER (WHERE l.owner = 'ours') OVER (ORDER BY l.entry_date, l.id ROWS UNBOUNDED PRECEDING) AS running_ours,
		  SUM(l.amount_cents) FILTER (WHERE l.owner = 'theirs') OVER (ORDER BY l.entry_date, l.id ROWS UNBOUNDED PRECEDING) AS running_theirs,
		  l.description, l.entry_date,
		  bp.id, bp.year, bp.month, bp.status,
		  l.transaction_id, lp.year, lp.month, COALESCE(lc.parent_id, lc.id)
		FROM kid_savings_ledger l
		LEFT JOIN periods bp ON bp.id = l.period_id
		LEFT JOIN transactions lt ON lt.id = l.transaction_id
		LEFT JOIN periods lp ON lp.id = lt.period_id
		LEFT JOIN categories lc ON lc.id = lt.category_id
		WHERE l.kid_id=$1 ORDER BY l.entry_date, l.id`, kidID)
	if err != nil {
		dbError(w, "getKidLedger", err)
		return
	}
	defer rows.Close()
	out := make([]row, 0)
	for rows.Next() {
		var ro row
		var ed time.Time
		var runOurs, runTheirs *int64
		var bpID *int64
		var bpYear, bpMonth *int
		var bpStatus *string
		var linkYear, linkMonth *int
		var linkCategory *int64
		if err := rows.Scan(&ro.ID, &ro.KidID, &ro.Owner, &ro.EntryType, &ro.AmountCents, &runOurs, &runTheirs, &ro.Description, &ed,
			&bpID, &bpYear, &bpMonth, &bpStatus,
			&ro.TransactionID, &linkYear, &linkMonth, &linkCategory); err != nil {
			dbError(w, "getKidLedger.scan", err)
			return
		}
		ro.Link = newLedgerLink(linkYear, linkMonth, linkCategory)
		if bpID != nil {
			ro.BookedPeriod = &bookedPeriodRef{ID: *bpID, Year: *bpYear, Month: *bpMonth, Status: *bpStatus}
		}
		if runOurs != nil {
			ro.RunningOursCents = *runOurs
		}
		if runTheirs != nil {
			ro.RunningTheirsCents = *runTheirs
		}
		ro.EntryDate = ed.Format("2006-01-02")
		out = append(out, ro)
	}
	if err := rows.Err(); err != nil {
		dbError(w, "getKidLedger", err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateKidLedgerEntry(w http.ResponseWriter, r *http.Request) {
	kidID, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Owner       string  `json:"owner"`
		EntryType   string  `json:"entryType"`
		AmountCents int64   `json:"amountCents"`
		Description string  `json:"description"`
		EntryDate   *string `json:"entryDate"`
		PeriodID    *int64  `json:"periodId"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	switch body.Owner {
	case "ours", "theirs":
	default:
		Error(w, http.StatusBadRequest, "bad_request", "invalid owner")
		return
	}
	switch body.EntryType {
	case "deposit":
		// Deposits reach a kid account only through a month: a transaction with
		// a kid destination owns its deposit row (see ledger.SyncTransactionLedger).
		Error(w, http.StatusBadRequest, "deposit_via_month", "Kid deposits are entered as transactions in the month")
		return
	case "opening_balance", "withdrawal", "interest", "adjustment":
	default:
		Error(w, http.StatusBadRequest, "bad_request", "invalid entry_type")
		return
	}
	if body.EntryType == "withdrawal" && body.AmountCents > 0 {
		body.AmountCents = -body.AmountCents
	}
	if body.EntryType == "interest" && body.AmountCents <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "interest must be a positive amount")
		return
	}
	if err := validateSignedAmountCents(body.AmountCents); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	// Kid ledger entries carry their own entry_date, so the locked-year guard
	// has to be applied against that date.
	year, ok := entryYear(body.EntryDate)
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate must be YYYY-MM-DD")
		return
	}
	if body.PeriodID != nil && body.EntryType != "withdrawal" {
		Error(w, http.StatusBadRequest, "bad_request", "periodId is only allowed for withdrawals")
		return
	}
	if body.PeriodID == nil && !isYearWritable(r.Context(), s.pool, w, year) {
		return
	}
	// A period-booked withdrawal holds the period lock, and an opening balance
	// locks the kid row, so neither can interleave with a concurrent write.
	var tx pgx.Tx
	if body.PeriodID != nil || body.EntryType == "opening_balance" {
		if tx, ok = s.beginLockedWrite(w, r, "createKidLedgerEntry", body.PeriodID, year); !ok {
			return
		}
		defer tx.Rollback(r.Context())
	}
	var q querier = s.pool
	if tx != nil {
		q = tx
	}
	if body.PeriodID != nil {
		var archived bool
		if err := q.QueryRow(r.Context(), `SELECT archived_at IS NOT NULL FROM kids WHERE id=$1`, kidID).Scan(&archived); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				Error(w, http.StatusNotFound, "not_found", "kid not found")
				return
			}
			dbError(w, "createKidLedgerEntry kid", err)
			return
		}
		if archived {
			Error(w, http.StatusConflict, "invalid_kid", "savings withdrawals need an active kid")
			return
		}
	}
	if body.EntryType == "opening_balance" {
		if err := q.QueryRow(r.Context(), `SELECT 1 FROM kids WHERE id=$1 FOR UPDATE`, kidID).Scan(new(int)); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				Error(w, http.StatusNotFound, "not_found", "kid not found")
				return
			}
			dbError(w, "createKidLedgerEntry lock", err)
			return
		}
		var hasRows bool
		if err := q.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM kid_savings_ledger WHERE kid_id=$1 AND owner=$2)`, kidID, body.Owner).Scan(&hasRows); err != nil {
			dbError(w, "createKidLedgerEntry openingBalance", err)
			return
		}
		if hasRows {
			Error(w, http.StatusConflict, "opening_balance_exists", "an opening balance can only be entered while this owner's sub-account has no savings entries")
			return
		}
	}
	var id int64
	var storedDate time.Time
	if err := q.QueryRow(r.Context(),
		`INSERT INTO kid_savings_ledger (kid_id,owner,entry_type,amount_cents,description,entry_date,period_id) VALUES ($1,$2,$3,$4,$5,COALESCE($6,CURRENT_DATE),$7) RETURNING id, entry_date`,
		kidID, body.Owner, body.EntryType, body.AmountCents, body.Description, body.EntryDate, body.PeriodID).Scan(&id, &storedDate); err != nil {
		mapDBError(w, "createKidLedgerEntry", err)
		return
	}
	if tx != nil {
		if err := tx.Commit(r.Context()); err != nil {
			dbError(w, "createKidLedgerEntry commit", err)
			return
		}
	}
	s.auditLog(r.Context(), "kid.entry", "kid", kidID, map[string]any{"owner": body.Owner, "entryType": body.EntryType, "amountCents": body.AmountCents, "description": body.Description})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "kidId": kidID, "owner": body.Owner, "entryType": body.EntryType, "amountCents": body.AmountCents, "description": body.Description, "entryDate": storedDate.Format("2006-01-02"), "periodId": body.PeriodID})
}

func (s *Server) handleUpdateKidLedgerEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var body struct {
		Owner       string `json:"owner"`
		AmountCents int64  `json:"amountCents"`
	}
	if err := DecodeJSON(r, &body); err != nil {
		badRequest(w, err)
		return
	}
	var kidID int64
	var entryType string
	var entryDate time.Time
	var transactionID, periodID *int64
	if err := s.pool.QueryRow(r.Context(), `SELECT kid_id, entry_type, entry_date, transaction_id, period_id FROM kid_savings_ledger WHERE id=$1`, id).Scan(&kidID, &entryType, &entryDate, &transactionID, &periodID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "entry not found")
			return
		}
		dbError(w, "updateKidLedgerEntry.lookup", err)
		return
	}
	if transactionID != nil {
		Error(w, http.StatusConflict, "linked_to_transaction", "this deposit comes from a transaction; edit the transaction instead")
		return
	}
	// The period's shared lock is held until commit, so this write cannot
	// slip in while the month is being closed.
	tx, ok := s.beginLockedWrite(w, r, "updateKidLedgerEntry", periodID, 0)
	if !ok {
		return
	}
	defer tx.Rollback(r.Context())
	if !isYearWritable(r.Context(), tx, w, entryDate.Year()) {
		return
	}
	switch body.Owner {
	case "ours", "theirs":
	default:
		Error(w, http.StatusBadRequest, "bad_request", "invalid owner")
		return
	}
	amount := body.AmountCents
	if entryType == "withdrawal" && amount > 0 {
		amount = -amount
	}
	if entryType == "interest" && amount <= 0 {
		Error(w, http.StatusBadRequest, "bad_request", "interest must be a positive amount")
		return
	}
	if err := validateSignedAmountCents(amount); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	tag, err := tx.Exec(r.Context(), `UPDATE kid_savings_ledger SET owner=$2, amount_cents=$3 WHERE id=$1`, id, body.Owner, amount)
	if err != nil {
		mapDBError(w, "updateKidLedgerEntry", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		dbError(w, "updateKidLedgerEntry commit", err)
		return
	}
	s.auditLog(r.Context(), "kid.entry.update", "kid", kidID, map[string]any{"entryId": id, "owner": body.Owner, "amountCents": amount})
	JSON(w, http.StatusOK, map[string]any{"id": id, "kidId": kidID, "owner": body.Owner, "entryType": entryType, "amountCents": amount})
}

// insertKidWithdrawal books a kid withdrawal into a month (POST
// /api/periods/{id}/savings-withdrawals). Its amount counts toward that month's
// surplus, like a pot withdrawal. The kid must exist and not be archived.
func (s *Server) insertKidWithdrawal(w http.ResponseWriter, r *http.Request, kidID int64, owner string, amountCents int64, description, entryDate string, periodID int64) {
	ctx := r.Context()
	amount := -amountCents
	if err := validateSignedAmountCents(amount); err != nil {
		Error(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	year, ok := entryYear(&entryDate)
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "entryDate must be YYYY-MM-DD")
		return
	}
	var archived bool
	if err := s.pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM kids WHERE id=$1`, kidID).Scan(&archived); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "kid not found")
			return
		}
		dbError(w, "insertKidWithdrawal kid", err)
		return
	}
	if archived {
		Error(w, http.StatusConflict, "invalid_kid", "savings withdrawals need an active kid")
		return
	}
	tx, ok := s.beginLockedWrite(w, r, "insertKidWithdrawal", &periodID, year)
	if !ok {
		return
	}
	defer tx.Rollback(ctx)
	var id int64
	var storedDate time.Time
	if err := tx.QueryRow(ctx,
		`INSERT INTO kid_savings_ledger (kid_id,owner,entry_type,amount_cents,description,entry_date,period_id) VALUES ($1,$2,'withdrawal',$3,$4,$5,$6) RETURNING id, entry_date`,
		kidID, owner, amount, description, entryDate, periodID).Scan(&id, &storedDate); err != nil {
		mapDBError(w, "insertKidWithdrawal", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		dbError(w, "insertKidWithdrawal commit", err)
		return
	}
	s.auditLog(ctx, "kid.entry", "kid", kidID, map[string]any{"owner": owner, "entryType": "withdrawal", "amountCents": amount, "description": description, "periodId": periodID})
	JSON(w, http.StatusCreated, map[string]any{"id": id, "kidId": kidID, "owner": owner, "entryType": "withdrawal", "amountCents": amount, "description": description, "entryDate": storedDate.Format("2006-01-02"), "periodId": periodID})
}

func (s *Server) handleDeleteKidLedgerEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(r, "id")
	if !ok {
		Error(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var kidID int64
	var entryDate time.Time
	var transactionID, periodID *int64
	if err := s.pool.QueryRow(r.Context(), `SELECT kid_id, entry_date, transaction_id, period_id FROM kid_savings_ledger WHERE id=$1`, id).Scan(&kidID, &entryDate, &transactionID, &periodID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "not_found", "entry not found")
			return
		}
		dbError(w, "deleteKidLedgerEntry.lookup", err)
		return
	}
	if transactionID != nil {
		Error(w, http.StatusConflict, "linked_to_transaction", "this deposit comes from a transaction; delete the transaction or mark it expected instead")
		return
	}
	var tx pgx.Tx
	if periodID != nil {
		if tx, ok = s.beginLockedWrite(w, r, "deleteKidLedgerEntry", periodID, entryDate.Year()); !ok {
			return
		}
		defer tx.Rollback(r.Context())
	} else if !isYearWritable(r.Context(), s.pool, w, entryDate.Year()) {
		return
	}
	var q querier = s.pool
	if tx != nil {
		q = tx
	}
	tag, err := q.Exec(r.Context(), `DELETE FROM kid_savings_ledger WHERE id=$1`, id)
	if err != nil {
		dbError(w, "deleteKidLedgerEntry", err)
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}
	if tx != nil {
		if err := tx.Commit(r.Context()); err != nil {
			dbError(w, "deleteKidLedgerEntry commit", err)
			return
		}
	}
	s.auditLog(r.Context(), "kid.entry.delete", "kid", kidID, map[string]any{"entryId": id})
	w.WriteHeader(http.StatusNoContent)
}
