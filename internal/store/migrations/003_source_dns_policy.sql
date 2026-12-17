-- Store safe extracted proxy-server-nameserver-policy for private-DNS subscription domains

ALTER TABLE sources ADD COLUMN dns_policy_json TEXT NOT NULL DEFAULT '{}';
