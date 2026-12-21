-- +goose Up

-- ---------------------------------------------------------------------------
-- Savings deposits booked from the month page ("Stortingen spaargeld").
--
-- categories.is_savings_deposit marks the one category whose transactions the
-- section shows and books into: an existing category chosen in Settings, or a
-- "Sparen" category the first deposit creates. At most one carries the flag.
--
-- transactions.repeats says whether copy-forward (copyPeriodTemplate) copies the
-- row into the next month. Every existing row keeps copying as before (true); a
-- one-off deposit is booked with false so it does not come back every month.
-- ---------------------------------------------------------------------------

ALTER TABLE categories ADD COLUMN is_savings_deposit BOOLEAN NOT NULL DEFAULT false;

CREATE UNIQUE INDEX categories_one_savings_deposit_idx ON categories (is_savings_deposit) WHERE is_savings_deposit;

ALTER TABLE transactions ADD COLUMN repeats BOOLEAN NOT NULL DEFAULT true;

-- +goose Down

ALTER TABLE transactions DROP COLUMN repeats;
DROP INDEX categories_one_savings_deposit_idx;
ALTER TABLE categories DROP COLUMN is_savings_deposit;
