-- +goose Up

-- ---------------------------------------------------------------------------
-- A fixed budget line (one that does not track transactions) gets the same
-- expected/paid status as a transaction.
--
-- An expected fixed line is shown but does not count toward the month's
-- totals until it is marked paid, and a month cannot close while a fixed line
-- with a non-zero amount is still expected. A tracked line's status is not
-- used: its transactions carry their own.
--
-- Existing lines are paid, except fixed lines with an amount in months that
-- are still open: those bills have not been confirmed yet, so they start
-- expected like every line a new month gets from now on.
-- ---------------------------------------------------------------------------

ALTER TABLE budget_lines ADD COLUMN status TEXT NOT NULL DEFAULT 'paid' CHECK (status IN ('expected', 'paid'));

UPDATE budget_lines bl SET status = 'expected'
FROM periods p
WHERE p.id = bl.period_id AND p.status = 'open'
  AND NOT bl.tracks_transactions AND bl.amount_cents <> 0;

-- +goose Down

ALTER TABLE budget_lines DROP COLUMN status;
