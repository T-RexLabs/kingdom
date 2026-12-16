-- Governance's steps are recorded by Kingdom without a model, so its saved
-- guidance and communication style were never sent anywhere. Only roles that
-- run a model have agent settings.
DELETE FROM agent_role_configuration WHERE role_id = 'governance';
