package ledger

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Destination is where a paid expense transaction's money goes: a pot, or a
// kid's savings under one owner ("ours" or "theirs"). nil means no destination.
type Destination struct {
	PotID *int64  `json:"potId,omitempty"`
	KidID *int64  `json:"kidId,omitempty"`
	Owner *string `json:"owner,omitempty"`
}

// DestinationView is a Destination with the display names filled in, for responses.
type DestinationView struct {
	PotID   *int64  `json:"potId,omitempty"`
	PotName *string `json:"potName,omitempty"`
	KidID   *int64  `json:"kidId,omitempty"`
	KidName *string `json:"kidName,omitempty"`
	Owner   *string `json:"owner,omitempty"`
}

// ErrLineNotTracked refuses to book a deposit for a transaction the month does
// not count as an expense: its category has no budget line there that sums
// transactions. The deposit would put money in a pot that no expense explains.
var ErrLineNotTracked = errors.New("this category has no budget line that sums its transactions in this month, so a linked transaction would not count as an expense")

// DestinationError is a refusal to use a destination (bad target, wrong shape).
// Database failures are returned as-is, so callers can tell the two apart.
type DestinationError struct {
	Message string
}

func (e *DestinationError) Error() string { return e.Message }

func invalidDestination(msg string) error { return &DestinationError{Message: msg} }

// ValidateDestination checks that d can receive money right now: a pot must
// exist, be a normal (non-carryover) pot and not be archived; a kid must exist,
// not be archived, and the owner must be ours or theirs. nil is always valid.
func ValidateDestination(ctx context.Context, q Querier, d *Destination) error {
	if d == nil {
		return nil
	}
	switch {
	case d.PotID != nil && d.KidID != nil:
		return invalidDestination("a destination is either a pot or a kid, not both")
	case d.PotID != nil:
		if d.Owner != nil {
			return invalidDestination("owner only applies to a kid destination")
		}
		var kind string
		var archived bool
		err := q.QueryRow(ctx, `SELECT kind, archived_at IS NOT NULL FROM pots WHERE id=$1`, *d.PotID).Scan(&kind, &archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalidDestination("pot not found")
		}
		if err != nil {
			return err
		}
		if kind != "normal" {
			return invalidDestination("the carryover pot cannot be a savings destination")
		}
		if archived {
			return invalidDestination("pot is archived")
		}
	case d.KidID != nil:
		if d.Owner == nil || (*d.Owner != "ours" && *d.Owner != "theirs") {
			return invalidDestination("owner must be ours or theirs")
		}
		var archived bool
		err := q.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM kids WHERE id=$1`, *d.KidID).Scan(&archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalidDestination("kid not found")
		}
		if err != nil {
			return err
		}
		if archived {
			return invalidDestination("kid is archived")
		}
	default:
		return invalidDestination("destination needs a potId or a kidId")
	}
	return nil
}

// DestinationFromColumns builds a Destination from the nullable destination
// columns of a row. A kid without an owner, or an owner without a kid, is not a
// destination; nil is returned for that and for an empty row.
func DestinationFromColumns(potID, kidID *int64, owner *string) *Destination {
	switch {
	case potID != nil:
		return &Destination{PotID: potID}
	case kidID != nil && owner != nil:
		return &Destination{KidID: kidID, Owner: owner}
	}
	return nil
}

// LoadDestinationView resolves the names of a destination for a response.
func LoadDestinationView(ctx context.Context, q Querier, d *Destination) (*DestinationView, error) {
	if d == nil {
		return nil, nil
	}
	v := &DestinationView{}
	if d.PotID != nil {
		var name string
		if err := q.QueryRow(ctx, `SELECT name FROM pots WHERE id=$1`, *d.PotID).Scan(&name); err != nil {
			return nil, err
		}
		v.PotID, v.PotName = d.PotID, &name
		return v, nil
	}
	if d.KidID != nil {
		var name string
		if err := q.QueryRow(ctx, `SELECT name FROM kids WHERE id=$1`, *d.KidID).Scan(&name); err != nil {
			return nil, err
		}
		v.KidID, v.KidName, v.Owner = d.KidID, &name, d.Owner
	}
	return v, nil
}

// SyncTransactionLedger makes the ledger rows of one transaction match the
// transaction. The transaction row is locked, both linked rows are removed, and
// when the transaction is paid and has a destination exactly one deposit is
// inserted: amount and description from the transaction, dated tx_date (or the
// first day of its period when undated). Expected transactions get no rows.
// It is idempotent. Returns the calendar year of the inserted entry, 0 if none.
func SyncTransactionLedger(ctx context.Context, q Querier, txID int64) (int, error) {
	var status, description string
	var txDate *time.Time
	var amountCents int64
	var periodYear, periodMonth int
	var potID, kidID *int64
	var owner *string
	var periodID, categoryID int64
	if err := q.QueryRow(ctx, `
		SELECT t.status, t.tx_date, t.description, t.amount_cents, p.year, p.month,
		       t.dest_pot_id, t.dest_kid_id, t.dest_kid_owner, t.period_id, t.category_id
		FROM transactions t JOIN periods p ON p.id = t.period_id
		WHERE t.id=$1 FOR UPDATE OF t`, txID).
		Scan(&status, &txDate, &description, &amountCents, &periodYear, &periodMonth, &potID, &kidID, &owner, &periodID, &categoryID); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `DELETE FROM pot_ledger WHERE transaction_id=$1`, txID); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `DELETE FROM kid_savings_ledger WHERE transaction_id=$1`, txID); err != nil {
		return 0, err
	}
	dest := DestinationFromColumns(potID, kidID, owner)
	if status != "paid" || dest == nil {
		return 0, nil
	}
	var tracked bool
	if err := q.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM budget_lines bl JOIN category_rollup cr ON cr.category_id = bl.category_id
			WHERE bl.period_id=$1 AND cr.member_id=$2 AND bl.tracks_transactions)`,
		periodID, categoryID).Scan(&tracked); err != nil {
		return 0, err
	}
	if !tracked {
		return 0, ErrLineNotTracked
	}
	entryDate := time.Date(periodYear, time.Month(periodMonth), 1, 0, 0, 0, 0, time.UTC)
	if txDate != nil {
		entryDate = *txDate
	}
	if dest.PotID != nil {
		if _, err := q.Exec(ctx, `
			INSERT INTO pot_ledger (pot_id, entry_type, amount_cents, description, entry_date, transaction_id)
			VALUES ($1,'deposit',$2,$3,$4,$5)`,
			*dest.PotID, amountCents, description, entryDate, txID); err != nil {
			return 0, err
		}
	} else {
		if _, err := q.Exec(ctx, `
			INSERT INTO kid_savings_ledger (kid_id, owner, entry_type, amount_cents, description, entry_date, transaction_id)
			VALUES ($1,$2,'deposit',$3,$4,$5,$6)`,
			*dest.KidID, *dest.Owner, amountCents, description, entryDate, txID); err != nil {
			return 0, err
		}
	}
	return entryDate.Year(), nil
}

// LinkedEntryYears returns the entry years of the ledger rows linked to a
// transaction (at most one in practice). Used to check locked years before a
// change that would remove them.
func LinkedEntryYears(ctx context.Context, q Querier, txID int64) ([]int, error) {
	rows, err := q.Query(ctx, `
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM pot_ledger WHERE transaction_id=$1
		UNION ALL
		SELECT EXTRACT(YEAR FROM entry_date)::int FROM kid_savings_ledger WHERE transaction_id=$1`, txID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var years []int
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		years = append(years, y)
	}
	return years, rows.Err()
}

// ResolveDefaultDestination picks the destination a new transaction in a
// category gets when none was chosen: the category's curated description preset
// whose text matches (case-insensitive, trimmed) if it has a usable target, else
// the category's savings pot. Targets that are archived, carryover or otherwise
// unusable are skipped. Returns nil when neither applies.
func ResolveDefaultDestination(ctx context.Context, q Querier, categoryID int64, description string) (*Destination, error) {
	var presetPot, presetKid *int64
	var presetOwner *string
	err := q.QueryRow(ctx, `
		SELECT p.target_pot_id, p.target_kid_id, p.target_owner
		FROM category_description_presets p
		LEFT JOIN pots po ON po.id = p.target_pot_id
		LEFT JOIN kids k ON k.id = p.target_kid_id
		WHERE p.category_id=$1
		  AND lower(trim(p.description)) = lower(trim($2))
		  AND (
		        (p.target_pot_id IS NOT NULL AND po.kind='normal' AND po.archived_at IS NULL)
		     OR (p.target_kid_id IS NOT NULL AND p.target_owner IS NOT NULL AND k.id IS NOT NULL AND k.archived_at IS NULL)
		  )
		ORDER BY p.sort_order, p.id
		LIMIT 1`, categoryID, strings.TrimSpace(description)).Scan(&presetPot, &presetKid, &presetOwner)
	switch {
	case err == nil:
		if d := DestinationFromColumns(presetPot, presetKid, presetOwner); d != nil {
			return d, nil
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}

	var catPot *int64
	err = q.QueryRow(ctx, `
		SELECT c.savings_pot_id FROM categories c
		JOIN pots po ON po.id = c.savings_pot_id
		WHERE c.id=$1 AND po.kind='normal' AND po.archived_at IS NULL`, categoryID).Scan(&catPot)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Destination{PotID: catPot}, nil
}

// IsDestinationError reports whether err is a refusal from ValidateDestination.
func IsDestinationError(err error) bool {
	var de *DestinationError
	return errors.As(err, &de)
}
