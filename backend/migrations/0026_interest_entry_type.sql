-- +goose Up

-- ---------------------------------------------------------------------------
-- Bank interest ("Rente") as its own ledger entry type, for pots and kid savings.
--
-- Interest is always a positive amount (money arriving) and is typically booked
-- once a year. It is not a month's flow: period_id stays NULL, so it is bucketed
-- by its entry_date like a manual deposit. The application enforces the sign and
-- the no-period rule; the CHECK only widens the set of known entry types.
-- ---------------------------------------------------------------------------

ALTER TABLE pot_ledger DROP CONSTRAINT pot_ledger_entry_type_check;
ALTER TABLE pot_ledger ADD CONSTRAINT pot_ledger_entry_type_check CHECK (entry_type IN
    ('allocation','carryover_out','withdrawal','deposit','interest','adjustment','opening_balance'));

ALTER TABLE kid_savings_ledger DROP CONSTRAINT kid_savings_ledger_entry_type_check;
ALTER TABLE kid_savings_ledger ADD CONSTRAINT kid_savings_ledger_entry_type_check CHECK (entry_type IN
    ('opening_balance','deposit','withdrawal','interest','adjustment'));

-- +goose Down

-- +goose StatementBegin
DO $$
DECLARE
    interest_rows INT;
BEGIN
    SELECT count(*) INTO interest_rows FROM pot_ledger WHERE entry_type = 'interest';
    IF interest_rows > 0 THEN
        RAISE EXCEPTION
            'cannot remove the interest entry type: % pot_ledger row(s) have entry_type interest. '
            'Inspect them (SELECT id, pot_id, amount_cents, entry_date FROM pot_ledger WHERE entry_type = ''interest'') and delete or re-type them, then re-run.',
            interest_rows;
    END IF;

    SELECT count(*) INTO interest_rows FROM kid_savings_ledger WHERE entry_type = 'interest';
    IF interest_rows > 0 THEN
        RAISE EXCEPTION
            'cannot remove the interest entry type: % kid_savings_ledger row(s) have entry_type interest. '
            'Inspect them (SELECT id, kid_id, amount_cents, entry_date FROM kid_savings_ledger WHERE entry_type = ''interest'') and delete or re-type them, then re-run.',
            interest_rows;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE kid_savings_ledger DROP CONSTRAINT kid_savings_ledger_entry_type_check;
ALTER TABLE kid_savings_ledger ADD CONSTRAINT kid_savings_ledger_entry_type_check CHECK (entry_type IN
    ('opening_balance','deposit','withdrawal','adjustment'));

ALTER TABLE pot_ledger DROP CONSTRAINT pot_ledger_entry_type_check;
ALTER TABLE pot_ledger ADD CONSTRAINT pot_ledger_entry_type_check CHECK (entry_type IN
    ('allocation','carryover_out','withdrawal','deposit','adjustment','opening_balance'));
