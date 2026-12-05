-- +goose Up

-- ---------------------------------------------------------------------------
-- Savings withdrawals booked into a month.
--
-- A pot_ledger withdrawal may now carry period_id: the month it is booked in,
-- which counts toward that month's surplus (see domain.BookedWithdrawalCentsSQL).
-- period_id was already used by allocation rows (source period) and carryover_out
-- rows (next period), so the link is only meaningful for entry_type='withdrawal'.
-- source_period_id is reserved for allocation/carryover_out: reopen deletes
-- everything WHERE source_period_id=N, and a booked withdrawal must never be
-- swept up by that.
-- ---------------------------------------------------------------------------

-- +goose StatementBegin
DO $$
DECLARE
    bad_period INT;
    bad_source INT;
BEGIN
    SELECT count(*) INTO bad_period FROM pot_ledger
    WHERE period_id IS NOT NULL
      AND entry_type NOT IN ('allocation','carryover_out','withdrawal');
    IF bad_period > 0 THEN
        RAISE EXCEPTION
            'cannot add pot_ledger_period_link_chk: % pot_ledger row(s) have period_id set on an entry_type other than allocation, carryover_out or withdrawal. '
            'Inspect them (SELECT id, entry_type, period_id FROM pot_ledger WHERE period_id IS NOT NULL AND entry_type NOT IN (''allocation'',''carryover_out'',''withdrawal'')) and fix or clear period_id, then re-run.',
            bad_period;
    END IF;

    SELECT count(*) INTO bad_source FROM pot_ledger
    WHERE source_period_id IS NOT NULL
      AND entry_type NOT IN ('allocation','carryover_out');
    IF bad_source > 0 THEN
        RAISE EXCEPTION
            'cannot add pot_ledger_source_period_chk: % pot_ledger row(s) have source_period_id set on an entry_type other than allocation or carryover_out. '
            'Inspect them (SELECT id, entry_type, source_period_id FROM pot_ledger WHERE source_period_id IS NOT NULL AND entry_type NOT IN (''allocation'',''carryover_out'')) and fix or clear source_period_id, then re-run.',
            bad_source;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE pot_ledger ADD CONSTRAINT pot_ledger_period_link_chk
    CHECK (period_id IS NULL OR entry_type IN ('allocation','carryover_out','withdrawal'));

ALTER TABLE pot_ledger ADD CONSTRAINT pot_ledger_source_period_chk
    CHECK (source_period_id IS NULL OR entry_type IN ('allocation','carryover_out'));

-- +goose Down

ALTER TABLE pot_ledger DROP CONSTRAINT pot_ledger_source_period_chk;
ALTER TABLE pot_ledger DROP CONSTRAINT pot_ledger_period_link_chk;
