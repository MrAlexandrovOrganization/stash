-- An ordinary re-upload preserves items.id and may leave the old sent_at
-- behind. Neither the old receipt nor its timestamp belongs to the new key.
WITH current_items AS (
    SELECT i.id, i.created_at,
           CASE WHEN i.sent_at IS NOT NULL AND NOT EXISTS (
               SELECT 1 FROM telegram_receipts old
               WHERE old.item_id = i.id AND old.storage_path <> i.storage_path
                 AND old.sent_at = i.sent_at
           ) THEN i.sent_at END AS sent_at
    FROM items i
), first_receipt AS (
    SELECT DISTINCT ON (r.item_id)
           r.item_id, r.sent_at, r.bot_namespace, r.chat_id, r.message_id,
           NULLIF(r.media_group_id, '') AS album
    FROM telegram_receipts r
    JOIN items i ON i.id = r.item_id AND i.storage_path = r.storage_path
    ORDER BY r.item_id, r.sent_at, (r.media_group_id <> '') DESC,
             r.message_id, r.bot_namespace, r.chat_id
), events AS (
    SELECT i.id, i.created_at, COALESCE(r.sent_at, i.sent_at) AS sent_at,
           r.bot_namespace, r.chat_id, r.message_id, r.album
    FROM current_items i
    LEFT JOIN first_receipt r ON r.item_id = i.id
          AND (i.sent_at IS NULL OR r.sent_at <= i.sent_at)
), grouped AS (
    SELECT id, created_at, sent_at, message_id,
           CASE WHEN album IS NOT NULL THEN max(sent_at) OVER g END AS album_at,
           max(message_id) OVER g AS group_message, max(id) OVER g AS group_id
    FROM events
    WINDOW g AS (PARTITION BY bot_namespace, chat_id, album,
                              CASE WHEN album IS NULL THEN id END)
), ranked AS (
    SELECT id, sent_at, album_at, count(*) OVER () AS total,
           row_number() OVER (
               ORDER BY COALESCE(album_at, sent_at) DESC NULLS LAST,
                        group_message DESC NULLS LAST,
                        CASE WHEN sent_at IS NULL THEN created_at END DESC,
                        group_id DESC, message_id ASC, id DESC
           ) AS position
    FROM grouped
), page AS (
    -- Include the anchor to distinguish a removed cursor from the last item.
    -- Rank and fetch in the same statement so concurrent writes cannot split
    -- the count, cursor lookup and page across different snapshots.
    SELECT * FROM ranked
    WHERE position >= CASE WHEN $2::text = '' THEN 1
                           ELSE (SELECT position FROM ranked WHERE id = $2) END
    ORDER BY position
    LIMIT $1::integer + ($2 <> '')::integer
)
SELECT i.id, i.type, i.content_type, i.size, i.description, i.original_caption,
       i.tags, i.transcript, i.ai_description, i.created_at, i.updated_at,
       p.sent_at, p.album_at, i.embedding_image IS NOT NULL, p.total, p.position
FROM page p JOIN items i ON i.id = p.id
ORDER BY p.position;
