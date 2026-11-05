CREATE SCHEMA IF NOT EXISTS escrow;


CREATE TABLE escrow.users 
(
    Id            BIGSERIAL                    PRIMARY KEY,
    Username      VARCHAR(50)  NOT NULL UNIQUE CHECK(char_length(Username) BETWEEN 3 AND 50),
    Email         VARCHAR(150) NOT NULL UNIQUE CHECK(char_length(Email)    BETWEEN 5 AND 150),
    Password_hash VARCHAR(255) NOT NULL,
    Created_at    TIMESTAMPTZ  NOT NULL        DEFAULT now(),
    Updated_at    TIMESTAMPTZ NOT NULL         DEFAULT now()
);



CREATE TABLE escrow.wallets 
(
    Id              BIGSERIAL                PRIMARY KEY,
    User_id         BIGINT         NOT NULL UNIQUE,
    Balance         NUMERIC(18, 2) NOT NULL  DEFAULT 0.00  CHECK(Balance >= 0),
    Frozen_balance  NUMERIC(18, 2) NOT NULL  DEFAULT 0.00  CHECK(Frozen_balance >= 0),
    Currency        VARCHAR(3)     NOT NULL  DEFAULT 'USD' CHECK(char_length(Currency) = 3),
    Created_at      TIMESTAMPTZ    NOT NULL  DEFAULT now(),
    Updated_at      TIMESTAMPTZ    NOT NULL  DEFAULT now(),

    CONSTRAINT fk_user FOREIGN KEY (User_id) REFERENCES escrow.users(Id) ON DELETE CASCADE

);