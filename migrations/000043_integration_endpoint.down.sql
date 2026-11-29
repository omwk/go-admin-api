DELETE FROM sys_role_menu
WHERE menu_id IN (SELECT id FROM sys_menu WHERE permission_code = 'integration:call:read');
DELETE FROM sys_menu WHERE permission_code = 'integration:call:read';
DELETE FROM sys_role_permission
WHERE permission_id IN (SELECT id FROM sys_permission WHERE code = 'integration:call:read');
DELETE FROM sys_permission WHERE code = 'integration:call:read';
DROP TABLE integration_call_log;
DROP TABLE integration_endpoint;
