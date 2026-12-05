-- +goose Up

-- ---------------------------------------------------------------------------
-- Link paid expense transactions to a pot or kid savings ledger.
--
-- A transaction may carry a destination (a pot, or a kid + owner). When the
-- transaction is paid and has a destination, exactly one linked ledger row
-- (transaction_id set) exists. The transaction is the source of truth; the
-- linked rows are derived from it (internal/ledger.SyncTransactionLedger).
-- ---------------------------------------------------------------------------

ALTER TABLE transactions
    ADD COLUMN dest_pot_id    BIGINT REFERENCES pots(id),
    ADD COLUMN dest_kid_id    BIGINT REFERENCES kids(id),
    ADD COLUMN dest_kid_owner TEXT,
    ADD CONSTRAINT transactions_dest_single_chk CHECK (dest_pot_id IS NULL OR dest_kid_id IS NULL),
    ADD CONSTRAINT transactions_dest_kid_owner_chk CHECK (dest_kid_owner IN ('ours','theirs') OR dest_kid_owner IS NULL),
    ADD CONSTRAINT transactions_dest_kid_pair_chk CHECK ((dest_kid_id IS NULL) = (dest_kid_owner IS NULL));

ALTER TABLE pot_ledger
    ADD COLUMN transaction_id BIGINT REFERENCES transactions(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX pot_ledger_transaction_uidx ON pot_ledger (transaction_id) WHERE transaction_id IS NOT NULL;

ALTER TABLE pot_ledger ADD CONSTRAINT pot_ledger_transaction_chk
    CHECK (transaction_id IS NULL OR (entry_type = 'deposit' AND period_id IS NULL AND source_period_id IS NULL));

ALTER TABLE kid_savings_ledger
    ADD COLUMN transaction_id BIGINT REFERENCES transactions(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX kid_savings_ledger_transaction_uidx ON kid_savings_ledger (transaction_id) WHERE transaction_id IS NOT NULL;

ALTER TABLE kid_savings_ledger ADD CONSTRAINT kid_savings_ledger_transaction_chk
    CHECK (transaction_id IS NULL OR entry_type = 'deposit');

ALTER TABLE categories
    ADD COLUMN savings_pot_id BIGINT REFERENCES pots(id) ON DELETE SET NULL;

-- PostgreSQL only accepts a SET NULL column list when those columns are part of
-- the foreign key, so target_owner cannot be cleared together with target_kid_id.
-- Kids are archived, never hard-deleted, by the app; a preset whose kid row is
-- removed loses its kid target (target_kid_id NULL) and reads treat an orphaned
-- target_owner as no target.
ALTER TABLE category_description_presets
    ADD COLUMN target_pot_id  BIGINT REFERENCES pots(id) ON DELETE SET NULL,
    ADD COLUMN target_kid_id  BIGINT REFERENCES kids(id) ON DELETE SET NULL,
    ADD COLUMN target_owner   TEXT,
    ADD CONSTRAINT category_description_presets_target_owner_chk CHECK (target_owner IN ('ours','theirs') OR target_owner IS NULL),
    ADD CONSTRAINT category_description_presets_target_single_chk CHECK (target_pot_id IS NULL OR target_kid_id IS NULL);

-- +goose Down

ALTER TABLE category_description_presets
    DROP CONSTRAINT category_description_presets_target_single_chk,
    DROP CONSTRAINT category_description_presets_target_owner_chk,
    DROP COLUMN target_owner,
    DROP COLUMN target_kid_id,
    DROP COLUMN target_pot_id;

ALTER TABLE categories DROP COLUMN savings_pot_id;

ALTER TABLE kid_savings_ledger DROP CONSTRAINT kid_savings_ledger_transaction_chk;
DROP INDEX kid_savings_ledger_transaction_uidx;
ALTER TABLE kid_savings_ledger DROP COLUMN transaction_id;

ALTER TABLE pot_ledger DROP CONSTRAINT pot_ledger_transaction_chk;
DROP INDEX pot_ledger_transaction_uidx;
ALTER TABLE pot_ledger DROP COLUMN transaction_id;

ALTER TABLE transactions
    DROP CONSTRAINT transactions_dest_kid_pair_chk,
    DROP CONSTRAINT transactions_dest_kid_owner_chk,
    DROP CONSTRAINT transactions_dest_single_chk,
    DROP COLUMN dest_kid_owner,
    DROP COLUMN dest_kid_id,
    DROP COLUMN dest_pot_id;
