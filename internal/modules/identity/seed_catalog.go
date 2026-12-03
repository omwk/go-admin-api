package identity

import (
	"encoding/json"

	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/omwk/go-admin-api/internal/modules/identity/repo"
)

func seedMenus() []repo.SeedMenu {
	return []repo.SeedMenu{
		seedMenu("系统", "dir", "/system", "", "", "", 1),
		seedMenu("用户", "menu", "/system/users", "/system", "system/user/index", permission.SystemUserList, 1),
		seedMenu("菜单", "menu", "/system/menus", "/system", "system/menu/index", permission.SystemMenuList, 2),
		seedMenu("角色", "menu", "/system/roles", "/system", "system/role/index", permission.SystemRoleList, 3),
		seedMenu("部门", "menu", "/system/depts", "/system", "system/dept/index", permission.SystemUserList, 4),
		seedMenu("通知中心", "menu", "/system/notifications", "/system", "system/notification/index", permission.SystemNotifyList, 5),
		seedMenu("通知渠道", "menu", "/system/notifications/channels", "/system", "system/notification/channels", permission.SystemNotifyManage, 6),
		seedMenu("标记已读", "button", "/system/notifications/read", "/system/notifications", "", permission.SystemNotifyRead, 1),
		seedMenu("新建部门", "button", "/system/depts/create", "/system/depts", "", permission.SystemDeptCreate, 1),
		seedMenu("编辑部门", "button", "/system/depts/update", "/system/depts", "", permission.SystemDeptUpdate, 2),
		seedMenu("删除部门", "button", "/system/depts/delete", "/system/depts", "", permission.SystemDeptDelete, 3),
		seedMenu("交易", "dir", "/trade", "", "", "", 2),
		seedMenu("订单", "menu", "/trade/orders", "/trade", "trade/order/index", permission.TradeOrderList, 1),
		seedMenu("查看订单", "button", "/trade/orders/view", "/trade/orders", "", permission.TradeOrderList, 1),
		seedMenu("客户", "dir", "/crm", "", "", "", 4),
		seedMenu("客户列表", "menu", "/crm/customers", "/crm", "crm/customer/index", permission.CRMCustomerList, 1),
		seedMenu("询盘", "menu", "/crm/inquiries", "/crm", "crm/inquiry/index", permission.CRMInquiryList, 2),
		seedMenu("审计日志", "menu", "/system/audit-logs", "/system", "system/audit-log/index", permission.SystemAuditList, 7),
		seedMenu("登录历史", "menu", "/system/login-logs", "/system", "system/login-log/index", permission.SystemAuditList, 8),
		seedMenu("租户管理", "menu", "/system/tenants", "/system", "system/tenant/index", permission.SystemTenantList, 9),
		seedMenu("管理租户", "button", "/system/tenants/manage", "/system/tenants", "", permission.SystemTenantManage, 1),
		seedHiddenMenu("租户模板", "/system/tenants/templates", "/system/tenants", "system/tenant/index", permission.SystemTenantManage, 1),
		seedHiddenMenu("模板编辑", "/system/tenants/templates/:id", "/system/tenants", "system/tenant/template-editor", permission.SystemTenantManage, 2),
		seedMenu("数据字典", "menu", "/system/dicts", "/system", "system/dict/index", permission.SystemDictList, 10),
		seedMenu("系统配置", "menu", "/system/settings", "/system", "system/setting/index", permission.SystemSettingList, 11),
		seedMenu("存储配置", "menu", "/system/storage", "/system", "system/storage/index", permission.SystemStorageManage, 12),
		seedMenu("文件管理", "menu", "/system/files", "/system", "system/files/index", permission.SystemFileManage, 13),
		seedMenu("商品", "dir", "/catalog", "", "", "", 3),
		seedMenu("商品管理", "menu", "/catalog/products", "/catalog", "catalog/product/index", permission.ProductSPUList, 1),
		seedHiddenMenu("商品详情", "/catalog/products/:id", "/catalog/products", "catalog/product/detail", permission.ProductSPURead, 1),
		seedMenu("开放平台", "dir", "/open-platform", "", "", "", 5),
		seedMenu("API 客户端", "menu", "/open-platform/clients", "/open-platform", "open-platform/clients/index", permission.GatewayClientList, 1),
		seedMenu("路由", "menu", "/open-platform/routes", "/open-platform", "open-platform/routes/index", permission.GatewayRouteList, 2),
		seedMenu("调用日志", "menu", "/open-platform/calls", "/open-platform", "open-platform/calls/index", permission.GatewayCallRead, 3),
		seedMenu("用量统计", "menu", "/open-platform/usage", "/open-platform", "open-platform/usage/index", permission.GatewayCallRead, 4),
		seedMenu("接入管理", "dir", "/integration", "", "", "", 6),
		seedMenu("接入定义", "menu", "/integration/definitions", "/integration", "integration/definitions/index", permission.IntegrationList, 1),
		seedMenu("端点", "menu", "/integration/endpoints", "/integration", "integration/endpoints/index", permission.IntegrationList, 2),
		seedMenu("调用日志", "menu", "/integration/calls", "/integration", "integration/calls/index", permission.IntegrationCallRead, 3),
		seedMenu("计费管理", "dir", "/billing", "", "", "", 7),
		seedMenu("钱包", "menu", "/billing/wallets", "/billing", "billing/wallets/index", permission.BillingWalletList, 1),
		seedMenu("兑换码", "menu", "/billing/codes", "/billing", "billing/codes/index", permission.BillingWalletRecharge, 2),
	}
}

func seedMenu(name, kind, path, parent, component, code string, order int) repo.SeedMenu {
	row := model.Menu{Name: name, Type: kind, Path: &path, Sort: order, Status: "active", Visible: true, Meta: json.RawMessage("{}")}
	if component != "" {
		row.Component = &component
	}
	if code != "" {
		row.PermissionCode = &code
	}
	return repo.SeedMenu{Row: row, ParentPath: parent}
}

func seedHiddenMenu(name, path, parent, component, code string, order int) repo.SeedMenu {
	menu := seedMenu(name, "menu", path, parent, component, code, order)
	menu.Row.Visible = false
	return menu
}

func seedRoles() []repo.SeedRole {
	allCodes, allPaths := []string{}, []string{}
	for _, item := range permission.All() {
		allCodes = append(allCodes, item.Code)
	}
	for _, menu := range seedMenus() {
		allPaths = append(allPaths, *menu.Row.Path)
	}
	return []repo.SeedRole{
		{Row: model.Role{Code: SuperAdminRoleCode, Name: "超级管理员", DataScope: "all", Status: "active"}, Permissions: allCodes, MenuPaths: allPaths},
		{Row: model.Role{Code: OperatorRoleCode, Name: "运营", DataScope: "self", Status: "active"}, Permissions: []string{permission.TradeOrderList}, MenuPaths: []string{"/trade", "/trade/orders", "/trade/orders/view"}},
		{Row: model.Role{Code: SalesRoleCode, Name: "销售", DataScope: "self", Status: "active"}, Permissions: []string{permission.CRMCustomerList, permission.CRMInquiryList}, MenuPaths: []string{"/crm", "/crm/customers", "/crm/inquiries"}},
	}
}
