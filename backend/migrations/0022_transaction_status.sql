-- +goose Up

ALTER TABLE transactions ADD COLUMN status TEXT NOT NULL DEFAULT 'paid' CHECK (status IN ('expected','paid'));
ALTER TABLE income_transactions ADD COLUMN status TEXT NOT NULL DEFAULT 'received' CHECK (status IN ('expected','received'));
CREATE INDEX transactions_expected_idx ON transactions(period_id) WHERE status='expected';
CREATE INDEX income_transactions_expected_idx ON income_transactions(period_id) WHERE status='expected';

-- +goose Down

DROP INDEX income_transactions_expected_idx;
DROP INDEX transactions_expected_idx;
ALTER TABLE income_transactions DROP COLUMN status;
ALTER TABLE transactions DROP COLUMN status;
