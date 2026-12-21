-- +goose Up

-- ---------------------------------------------------------------------------
-- Savings deposits booked from the month page ("Stortingen spaargeld").
--
-- categories.is_savings_deposit marks the one category whose transactions the
-- section shows and books into: an existing category chosen in Settings, or a
-- "Sparen" category the first deposit creates. At most one carries the flag.
--
-- categories.is_external_savings marks the one category for savings outside
-- the household's pots (a broker, another bank). Those deposits have no pot:
-- the section books them there with the institution's name as description,
-- picked from that category's description presets.
--
-- transactions.repeats says whether copy-forward (copyPeriodTemplate) copies the
-- row into the next month. Every existing row keeps copying as before (true); a
-- one-off deposit is booked with false so it does not come back every month.
-- ---------------------------------------------------------------------------

ALTER TABLE categories ADD COLUMN is_savings_deposit BOOLEAN NOT NULL DEFAULT false;

CREATE UNIQUE INDEX categories_one_savings_deposit_idx ON categories (is_savings_deposit) WHERE is_savings_deposit;

ALTER TABLE categories ADD COLUMN is_external_savings BOOLEAN NOT NULL DEFAULT false;

CREATE UNIQUE INDEX categories_one_external_savings_idx ON categories (is_external_savings) WHERE is_external_savings;

ALTER TABLE categories ADD CONSTRAINT categories_savings_kind_chk CHECK (NOT (is_savings_deposit AND is_external_savings));

ALTER TABLE transactions ADD COLUMN repeats BOOLEAN NOT NULL DEFAULT true;

-- +goose Down

ALTER TABLE transactions DROP COLUMN repeats;
ALTER TABLE categories DROP CONSTRAINT categories_savings_kind_chk;
DROP INDEX categories_one_external_savings_idx;
ALTER TABLE categories DROP COLUMN is_external_savings;
DROP INDEX categories_one_savings_deposit_idx;
ALTER TABLE categories DROP COLUMN is_savings_deposit;
