-- +goose Up

-- Category aliases mapped a column header of the old Fam_Finance workbook to
-- a parent category. That import format is gone; the app's own export names
-- every category outright, so nothing reads this table any more.
DROP TABLE category_aliases;

-- +goose Down

CREATE TABLE category_aliases (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    alias_name         TEXT NOT NULL UNIQUE,
    parent_category_id BIGINT NOT NULL REFERENCES categories(id) ON DELETE CASCADE
);
