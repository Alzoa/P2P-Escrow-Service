CREATE TABLE escrow.deals 
(
    id          BIGSERIAL                PRIMARY KEY,
    buyer_id    BIGINT          NOT NULL,
    seller_id   BIGINT          NOT NULL,
    amount      NUMERIC(18, 2)  NOT NULL CHECK(amount > 0),
    currency    VARCHAR(3)      NOT NULL DEFAULT 'USD'      CHECK (char_length(currency) = 3), 
    status      VARCHAR(20)     NOT NULL DEFAULT 'created'  CHECK (status IN ('created', 'funded', 'canceled', 'completed', 'disputed')),
    description TEXT NOT NULL            DEFAULT '',
    created_at  TIMESTAMPTZ     NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ     NOT NULL DEFAULT now(),

    CONSTRAINT fk_buyer FOREIGN KEY (buyer_id) REFERENCES escrow.users(id) ON DELETE RESTRICT,
    CONSTRAINT fk_seller FOREIGN KEY (seller_id) REFERENCES escrow.users(id) ON DELETE RESTRICT,
    CONSTRAINT chk_oneself_deals CHECK (buyer_id <> seller_id)
);

CREATE INDEX idx_deals_buyer ON escrow.deals (buyer_id);
CREATE INDEX idx_deals_seller ON escrow.deals (seller_id);
CREATE INDEX idx_deals_status ON escrow.deals (status);