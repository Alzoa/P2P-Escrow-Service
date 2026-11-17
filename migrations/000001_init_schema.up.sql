CREATE SCHEMA IF NOT EXISTS escrow;


CREATE TABLE escrow.users 
(
    id            BIGSERIAL                    PRIMARY KEY,
    username      VARCHAR(50)  NOT NULL UNIQUE CHECK(char_length(username) BETWEEN 3 AND 50),
    email         VARCHAR(150) NOT NULL UNIQUE CHECK(char_length(email)    BETWEEN 5 AND 150),
    password_hash VARCHAR(255) NOT NULL,
    created_at    TIMESTAMPTZ  NOT NULL        DEFAULT now(),
    updated_at    TIMESTAMPTZ  NOT NULL         DEFAULT now()
);



CREATE TABLE escrow.wallets 
(
    id              BIGSERIAL                PRIMARY KEY,
    user_id         BIGINT         NOT NULL UNIQUE,
    balance         NUMERIC(18, 2) NOT NULL  DEFAULT 0.00  CHECK(balance >= 0),
    frozen_balance  NUMERIC(18, 2) NOT NULL  DEFAULT 0.00  CHECK(frozen_balance >= 0),
    currency        VARCHAR(3)     NOT NULL  DEFAULT 'USD' CHECK(char_length(currency) = 3),
    created_at      TIMESTAMPTZ    NOT NULL  DEFAULT now(),
    updated_at      TIMESTAMPTZ    NOT NULL  DEFAULT now(),

    CONSTRAINT fk_user FOREIGN KEY (user_id) REFERENCES escrow.users(id) ON DELETE CASCADE

);