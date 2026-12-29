UPDATE items
SET tags = $2, updated_at = greatest(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE id = $1
RETURNING updated_at;
