-- +goose Up

-- ---------------------------------------------------------------------------
-- The savings categories become system categories.
--
-- The month page's savings section is the only place savings are booked; the
-- categories behind it (is_savings_deposit for pots and kids,
-- is_external_savings for brokers and other banks) are hidden from the
-- category lists, the expense table and Settings. So they must always exist:
-- the external institutions are the external category's description presets,
-- and Settings no longer offers a way to pick that category.
--
-- A database that already marked a category keeps it (name, id and history
-- unchanged); only a missing one is created.
-- ---------------------------------------------------------------------------

INSERT INTO categories (name, is_itemized, include_in_template, autofill_actual, is_savings_deposit, sort_order)
SELECT 'Sparen', true, true, true, true, COALESCE((SELECT MAX(sort_order)+1 FROM categories), 0)
WHERE NOT EXISTS (SELECT 1 FROM categories WHERE is_savings_deposit);

INSERT INTO categories (name, is_itemized, include_in_template, autofill_actual, is_external_savings, sort_order)
SELECT 'Extern sparen', true, true, true, true, COALESCE((SELECT MAX(sort_order)+1 FROM categories), 0)
WHERE NOT EXISTS (SELECT 1 FROM categories WHERE is_external_savings);

-- +goose Down

-- The categories may hold transactions by now; leave them in place.
SELECT 1;
