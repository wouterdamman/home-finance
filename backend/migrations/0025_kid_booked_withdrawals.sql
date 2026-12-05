-- +goose Up

-- ---------------------------------------------------------------------------
-- Kid savings withdrawals booked into a month.
--
-- A kid withdrawal is money taken off a kid's sub-account of the joint account;
-- it goes back to the joint account and is spent there as an ordinary expense.
-- So, like a pot withdrawal, it may carry period_id: the month it is booked in,
-- which counts toward that month's surplus (see domain.BookedWithdrawalsForPeriodSQL).
-- Only withdrawals can be booked; a linked transaction deposit can never be.
-- ---------------------------------------------------------------------------

ALTER TABLE kid_savings_ledger
    ADD COLUMN period_id BIGINT REFERENCES periods(id) ON DELETE CASCADE;

ALTER TABLE kid_savings_ledger ADD CONSTRAINT kid_savings_ledger_period_chk
    CHECK (period_id IS NULL OR entry_type = 'withdrawal');

ALTER TABLE kid_savings_ledger ADD CONSTRAINT kid_savings_ledger_period_not_linked_chk
    CHECK (period_id IS NULL OR transaction_id IS NULL);

CREATE INDEX kid_savings_ledger_period_idx ON kid_savings_ledger (period_id) WHERE period_id IS NOT NULL;

-- +goose Down

DROP INDEX kid_savings_ledger_period_idx;
ALTER TABLE kid_savings_ledger DROP CONSTRAINT kid_savings_ledger_period_not_linked_chk;
ALTER TABLE kid_savings_ledger DROP CONSTRAINT kid_savings_ledger_period_chk;
ALTER TABLE kid_savings_ledger DROP COLUMN period_id;
