INSERT INTO items (id, type, content_type, file_name, size, storage_path, created_at, sent_at)
SELECT '00000000-0000-0000-0000-' || lpad(n::text, 12, '0'),
       'image', 'image/jpeg', 'fixture.jpg', 10, 'fixture/' || n,
       '2026-02-01'::timestamptz,
       CASE WHEN n = 1 THEN '2025-01-01'::timestamptz END
FROM generate_series(1, 3000) n;

INSERT INTO telegram_receipts (origin, chat_id, message_id, sent_at, recovered_at,
                               media_group_id, caption, sha256, item_id, storage_path, created_item)
SELECT 'desktop_export', 1, n, '2025-01-02'::timestamptz + n * interval '1 second',
       now(), '', '', sha256(n::text::bytea), '00000000-0000-0000-0000-' || lpad(n::text, 12, '0'),
       'fixture/' || n, false
-- Item one also has an earlier timestamp on the item itself.
FROM generate_series(1, 2998) n;
