-- Keep both message namespaces separate. The sender's Desktop export and a
-- Bot API update need not use the same local message number for a private chat.
ALTER TABLE items ADD COLUMN sent_at TIMESTAMPTZ;
CREATE TABLE telegram_receipts (
    origin TEXT NOT NULL CHECK (origin IN ('bot_api','desktop_export','telegram_web')),
    chat_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL CHECK (message_id > 0),
    sent_at TIMESTAMPTZ NOT NULL,
    recovered_at TIMESTAMPTZ,
    media_group_id TEXT NOT NULL,
    caption TEXT NOT NULL,
    file_unique_id TEXT,
    sha256 BYTEA NOT NULL CHECK (octet_length(sha256) = 32),
    item_id TEXT REFERENCES items(id) ON DELETE SET NULL,
    storage_path TEXT NOT NULL,
    created_item BOOLEAN NOT NULL,
    bot_namespace BOOLEAN GENERATED ALWAYS AS (origin = 'bot_api') STORED,
    PRIMARY KEY (bot_namespace, chat_id, message_id),
    CHECK ((origin <> 'bot_api') = (recovered_at IS NOT NULL))
);
CREATE INDEX telegram_receipts_digest ON telegram_receipts (sha256);
CREATE INDEX telegram_receipts_item ON telegram_receipts (item_id);
