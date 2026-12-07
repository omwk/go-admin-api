package bootstrap

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

func TestBillingWalletScopeIntegrationAdminAndTenantIsolation(t *testing.T) {
	f := newBillingHTTPFixture(t, 0)
	owner := createObservationUser(t, f.gatewayHTTPFixture, 1, "wallet-scope-portal-owner", false, f.user.DepartmentID)
	managedOwner := createObservationUser(t, f.gatewayHTTPFixture, 1, "wallet-scope-managed-owner", false, f.user.DepartmentID)
	adminWallet, err := f.money.OpenAccount(f.ctx, billing.Actor{TenantID: 1, UserID: f.user.ID}, managedOwner.ID)
	require.NoError(t, err)
	before := adminWallet.BalanceCents

	w, body := f.manage(t, http.MethodPost, "/wallets/"+strconv.FormatInt(adminWallet.ID, 10)+"/recharge",
		map[string]any{"amount_cents": 75, "note": "managed wallet funding"}, "managed-wallet-funding")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var credited billing.Wallet
	require.NoError(t, json.Unmarshal(body["data"], &credited))
	require.EqualValues(t, 75, credited.BalanceCents)

	operator, operatorWallet := createWalletScopeOperator(t, f, managedOwner.ID)
	f.bearer = observationLogin(t, f.gatewayHTTPFixture, 1, operator.Username)
	w, body = f.manage(t, http.MethodPost, "/wallets/"+strconv.FormatInt(operatorWallet.ID, 10)+"/recharge",
		map[string]any{"amount_cents": 25, "note": "operator wallet funding"}, "operator-wallet-funding")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(body["data"], &credited))
	require.EqualValues(t, 100, credited.BalanceCents)
	w, body = f.manage(t, http.MethodGet, "/wallets/"+strconv.FormatInt(operatorWallet.ID, 10)+"/txns", nil, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var txns []struct {
		Type        string `json:"type"`
		AmountCents int64  `json:"amount_cents"`
	}
	require.NoError(t, json.Unmarshal(body["data"], &txns))
	require.Len(t, txns, 2)
	require.Equal(t, "topup", txns[0].Type)
	require.EqualValues(t, 25, txns[0].AmountCents)
	require.Equal(t, "topup", txns[1].Type)
	require.EqualValues(t, 75, txns[1].AmountCents)

	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var actors []struct {
		Type    string
		ActorID int64
	}
	require.NoError(t, q.Table("wallet_txn").Select("type,actor_id").Where("tenant_id=? AND wallet_id=? AND type='topup'", 1, adminWallet.ID).Order("id").Find(&actors).Error)
	require.Len(t, actors, 2)
	require.Equal(t, "topup", actors[0].Type)
	require.Equal(t, f.gatewayActor().UserID, actors[0].ActorID)
	require.Equal(t, "topup", actors[1].Type)
	require.Equal(t, operator.ID, actors[1].ActorID)
	t.Logf("#1 managed topups balance_cents=%d->%d; wallet=%d topup actor_ids=[%d,%d]", before, credited.BalanceCents, adminWallet.ID, actors[0].ActorID, actors[1].ActorID)
	t.Logf("#2/#3 non-super operator with billing wallet permissions read another owner's wallet transactions: HTTP %d", w.Code)

	foreign := addLoginTenant(t, f.identityFixture, "wallet-scope-foreign")
	foreignWallet, err := f.money.OpenAccount(f.ctx, billing.Actor{TenantID: foreign.TenantID, UserID: foreign.ID}, foreign.ID)
	require.NoError(t, err)
	w, body = f.manage(t, http.MethodPost, "/wallets/"+strconv.FormatInt(foreignWallet.ID, 10)+"/recharge",
		map[string]any{"amount_cents": 10, "note": "foreign wallet funding"}, "foreign-wallet-funding")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.JSONEq(t, "90101", string(body["code"]))
	t.Logf("#5 other tenant wallet=%d returned HTTP %d code=%s", foreignWallet.ID, w.Code, body["code"])

	ownerBearer := observationLogin(t, f.gatewayHTTPFixture, owner.TenantID, owner.Username)
	response := adminWalletRequest(t, f.handler, http.MethodGet, "/api/v1/admin/wallets", ownerBearer)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	ownerWallet, err := f.money.OpenAccount(f.ctx, billing.Actor{TenantID: 1, UserID: f.user.ID}, owner.ID)
	require.NoError(t, err)
	personal, err := (&billingStore{database: f.database}).OwnedWallet(f.ctx, billing.Actor{TenantID: 1, UserID: owner.ID}, adminWallet.ID)
	require.Error(t, err)
	require.Zero(t, personal.ID)
	personal, err = (&billingStore{database: f.database}).OwnedWallet(f.ctx, billing.Actor{TenantID: 1, UserID: owner.ID}, operatorWallet.ID)
	require.Error(t, err)
	require.Zero(t, personal.ID)
	personal, err = (&billingStore{database: f.database}).OwnedWallet(f.ctx, billing.Actor{TenantID: 1, UserID: owner.ID}, ownerWallet.ID)
	require.NoError(t, err)
	require.Equal(t, ownerWallet.ID, personal.ID)
	t.Logf("#4 portal user admin wallets HTTP %d; #6 owner-scoped lookup accepts own wallet %d and rejects another owner's wallet %d", response.Code, personal.ID, adminWallet.ID)
	require.Greater(t, credited.BalanceCents, before)
}

func createWalletScopeOperator(t *testing.T, f *billingHTTPFixture, ownerID int64) (model.User, billing.Wallet) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	role := model.Role{TenantID: 1, Code: "wallet-scope-operator", Name: "Wallet scope operator", DataScope: "custom", Status: "active"}
	require.NoError(t, q.Create(&role).Error)
	for _, code := range []string{permission.BillingWalletList, permission.BillingWalletRecharge} {
		grantBillingPermission(t, q, 1, role.ID, code)
	}
	user := model.User{TenantID: 1, Username: "wallet-scope-operator", PasswordHash: f.user.PasswordHash, DepartmentID: f.user.DepartmentID, Status: "active"}
	require.NoError(t, q.Create(&user).Error)
	require.NoError(t, q.Create(&model.UserRole{TenantID: 1, UserID: user.ID, RoleID: role.ID}).Error)
	wallet, err := f.money.OpenAccount(f.ctx, billing.Actor{TenantID: 1, UserID: f.user.ID}, ownerID)
	require.NoError(t, err)
	return user, wallet
}

func adminWalletRequest(t *testing.T, handler http.Handler, method, path, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, nil)
	request.Header.Set("Authorization", "Bearer "+bearer)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
