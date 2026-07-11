-- +goose Up
-- +goose StatementBegin
ALTER TABLE orders ADD COLUMN external_order_id TEXT;
ALTER TABLE orders ADD COLUMN side TEXT;
ALTER TABLE orders ALTER COLUMN order_no DROP NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE orders ALTER COLUMN order_no SET NOT NULL;
ALTER TABLE orders DROP COLUMN side;
ALTER TABLE orders DROP COLUMN external_order_id;
-- +goose StatementEnd
