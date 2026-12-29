SELECT id, updated_at, tags
FROM items WHERE id = ANY($1::text[])
ORDER BY id FOR UPDATE;
