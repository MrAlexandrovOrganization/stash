SELECT i.id, i.storage_path FROM items i JOIN telegram_receipts r
ON i.id=r.item_id AND i.storage_path=r.storage_path
WHERE r.sha256=$1 ORDER BY i.id LIMIT 1 FOR UPDATE OF i;
