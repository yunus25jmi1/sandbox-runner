-- Development tenant and API key. The key below is sha256("dev-key-change-me");
-- it is public by design and must never be reused outside local development.
-- Re-running this file is safe: both statements are idempotent.
INSERT INTO tenants (id, name)
VALUES ('8f0f8f8e-4a3b-4f1c-9d3e-2b7c5a6e1d40', 'dev')
ON CONFLICT DO NOTHING;

INSERT INTO api_keys (key_hash, tenant_id, label)
SELECT decode('57c8139db7290a9064aa57837c951138a32df40cca3aca526319f55651368823', 'hex'), id, 'dev'
FROM tenants
WHERE name = 'dev'
ON CONFLICT DO NOTHING;
