package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

type packageReconcileFunc func(context.Context, string, string) error

func (f packageReconcileFunc) ReconcileUserLimitsFor(ctx context.Context, userID, packageID string) error {
	return f(ctx, userID, packageID)
}

func (f packageReconcileFunc) VerifyUserCgroupFor(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func TestAutomationUserPackage_RetriesLimitsAfterPackageSaved(t *testing.T) {
	username := "fixture"
	user := &models.User{ID: "u1", Username: &username}
	cfg := billingCfg(newAbUsers(user))
	cfg.Packages = &abPackages{rows: map[string]*models.HostingPackage{"p1": {ID: "p1", Name: "Basic"}}}
	reconciles := 0
	cfg.LimitsReconciler = packageReconcileFunc(func(_ context.Context, userID, packageID string) error {
		if userID != user.ID || packageID != "p1" || user.PackageID == nil || *user.PackageID != packageID {
			t.Fatalf("limits reconcile ran before saving the requested package")
		}
		reconciles++
		if reconciles == 1 {
			return errors.New("agent temporarily unavailable")
		}
		return nil
	})

	body := `{"package_id":"p1"}`
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		router := abRouterWithBody(cfg, billingTok(), body)
		response := abReq(router, http.MethodPut, "/users/u1/package", body, billingTok())
		if response.Code != want {
			t.Fatalf("wanted %d, got %d: %s", want, response.Code, response.Body.String())
		}
	}
	if reconciles != 2 {
		t.Fatalf("same-package retry must dispatch another reconcile, got %d calls", reconciles)
	}
}

func TestAutomationUserPackage_RejectsMissingReconcilerBeforeWrite(t *testing.T) {
	username := "fixture"
	user := &models.User{ID: "u1", Username: &username}
	cfg := billingCfg(newAbUsers(user))
	cfg.Packages = &abPackages{rows: map[string]*models.HostingPackage{"p1": {ID: "p1", Name: "Basic"}}}
	body := `{"package_id":"p1"}`
	router := abRouterWithBody(cfg, billingTok(), body)
	response := abReq(router, http.MethodPut, "/users/u1/package", body, billingTok())
	if response.Code != http.StatusServiceUnavailable || user.PackageID != nil {
		t.Fatalf("expected refusal before package assignment, got %d: %s", response.Code, response.Body.String())
	}
}

type provisioningCgroupProbe struct {
	packageReconcileFunc
	packageID string
	verified  bool
	err       error
}

func (p provisioningCgroupProbe) VerifyUserCgroupFor(context.Context, string) (string, bool, error) {
	return p.packageID, p.verified, p.err
}

func TestAutomationInitialHostingLimitsChecksAppliedPackage(t *testing.T) {
	for _, test := range []struct {
		name            string
		observedPackage string
		applyErr        error
		readErr         error
		want            bool
	}{
		{name: "applied", observedPackage: "p1", want: true},
		{name: "package changed", observedPackage: "p2"},
		{name: "agent apply timed out", observedPackage: "p1", applyErr: context.DeadlineExceeded},
		{name: "agent verification timed out", observedPackage: "p1", readErr: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			probe := provisioningCgroupProbe{
				packageReconcileFunc: func(_ context.Context, user, pkg string) error {
					if user != "u1" || pkg != "p1" {
						t.Fatal("unexpected package application")
					}
					return test.applyErr
				},
				packageID: test.observedPackage, verified: true, err: test.readErr,
			}
			if got := applyInitialHostingLimits(context.Background(), AutomationConfig{LimitsReconciler: probe}, "u1", "p1"); got != test.want {
				t.Fatalf("verified = %v; want %v", got, test.want)
			}
		})
	}
}

func TestAutomationResourceLimitsRequiresReadScopeAndReportsNativePackage(t *testing.T) {
	id := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	cfg := billingCfg(newAbUsers(&models.User{ID: id}))
	cfg.LimitsReconciler = provisioningCgroupProbe{packageID: "p2", verified: true}
	for _, test := range []struct {
		scopes []string
		id     string
		want   int
	}{
		{scopes: []string{"read:users"}, id: id, want: http.StatusOK},
		{scopes: []string{"write:users"}, id: id, want: http.StatusForbidden},
		{scopes: []string{"read:users"}, id: "missing", want: http.StatusNotFound},
	} {
		tok := billingTok(test.scopes...)
		w := abReq(abRouter(cfg, tok), http.MethodGet, "/users/"+test.id+"/resource-limits", "", tok)
		if w.Code != test.want {
			t.Fatalf("expected %d, got %d: %s", test.want, w.Code, w.Body.String())
		}
		if test.want == http.StatusOK {
			body := decodeBody(t, w)
			if body["user_id"] != id || body["package_id"] != "p2" || body["resource_limits_verified"] != true {
				t.Fatalf("native verification tuple is wrong: %s", w.Body.String())
			}
		}
	}
}
