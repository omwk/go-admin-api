DELETE FROM sys_role_menu
WHERE menu_id IN (SELECT id FROM sys_menu WHERE permission_code IN ('integration:list', 'integration:manage', 'integration:debug'));
DELETE FROM sys_menu WHERE permission_code IN ('integration:list', 'integration:manage', 'integration:debug');
DELETE FROM sys_role_permission
WHERE permission_id IN (SELECT id FROM sys_permission WHERE code IN ('integration:list', 'integration:manage', 'integration:debug'));
DELETE FROM sys_permission WHERE code IN ('integration:list', 'integration:manage', 'integration:debug');
DROP TABLE integration;
ALTER TABLE sys_permission DROP CONSTRAINT sys_permission_module_check;
ALTER TABLE sys_permission ADD CONSTRAINT sys_permission_module_check
    CHECK (module IN ('system', 'shop', 'product', 'trade', 'crm', 'share', 'sync', 'gateway', 'billing'));
