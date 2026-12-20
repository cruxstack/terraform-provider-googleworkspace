// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

// Live acceptance tests run against a dedicated test tenant only when all of
// these are set, and the tenant guard passes. Otherwise tests use the fake.
const (
	envAccCustomerID  = "GOOGLEWORKSPACE_ACC_CUSTOMER_ID"
	envAccDomain      = "GOOGLEWORKSPACE_ACC_DOMAIN"
	envAccAllowTenant = "GOOGLEWORKSPACE_ACC_ALLOW_TENANT"
	envAccDomainTests = "GOOGLEWORKSPACE_ACC_DOMAIN_TESTS"
	accGuardOrgUnit   = "/tf-acc-guard"
	accPrefix         = "tf-acc-"
)

// testEnv is what a test runs against: the fake, or a live test tenant.
type testEnv struct {
	t       *testing.T
	Fake    *fake.Server
	Client  *workspace.Client
	Domain  string
	Prefix  string
	Factory map[string]func() (tfprotov6.ProviderServer, error)
}

func liveMode() bool {
	return os.Getenv(envAccCustomerID) != "" && os.Getenv(envAccDomain) != ""
}

// newTestEnv returns an environment and skips the test unless TF_ACC is set.
func newTestEnv(t *testing.T, quirks ...func(*fake.Quirks)) *testEnv {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test: set TF_ACC=1 (runs against the fake API unless a live tenant is configured)")
	}
	ctx := context.Background()
	env := &testEnv{t: t, Prefix: accPrefix + strings.ToLower(acctest.RandString(8))}
	if liveMode() {
		env.Domain = os.Getenv(envAccDomain)
		c, err := workspace.New(ctx, workspace.Config{CustomerID: os.Getenv(envAccCustomerID), AccessToken: os.Getenv(EnvAccessToken),
			AccessTokenFrom: EnvAccessToken, Credentials: os.Getenv(EnvCredentials), CredentialsFrom: EnvCredentials,
			ImpersonateServiceAccount: os.Getenv(EnvImpersonateServiceAccount), ImpersonatedUserEmail: os.Getenv(EnvImpersonatedUserEmail),
			Scopes: accScopes})
		if err != nil {
			t.Fatalf("live acceptance credentials: %v", err)
		}
		env.Client = c
		guardTenant(t, c)
		env.Factory = map[string]func() (tfprotov6.ProviderServer, error){
			"googleworkspace": providerserver.NewProtocol6WithError(New("acc")()),
		}
		return env
	}

	srv := fake.New()
	t.Cleanup(srv.Close)
	for _, q := range quirks {
		q(&srv.Quirks)
	}
	env.Fake = srv
	env.Domain = fake.PrimaryDomain
	opts := []workspace.Option{workspace.WithTestEndpoint(srv.URL), workspace.WithFastTiming()}
	c, err := workspace.New(ctx, workspace.Config{AccessToken: fake.AdminToken, AccessTokenFrom: "test"}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	env.Client = c
	env.Factory = map[string]func() (tfprotov6.ProviderServer, error){
		"googleworkspace": providerserver.NewProtocol6WithError(New("acc", opts...)()),
	}
	return env
}

// guardTenant refuses to run against a tenant that isn't marked for tests.
func guardTenant(t *testing.T, c *workspace.Client) {
	t.Helper()
	ctx := context.Background()
	want := os.Getenv(envAccCustomerID)
	if os.Getenv(envAccAllowTenant) != want {
		t.Fatalf("%s must equal %s to run live acceptance tests", envAccAllowTenant, envAccCustomerID)
	}
	cust, err := c.Directory.Customers.Get(workspace.DefaultCustomerID).Context(ctx).Do()
	if err != nil {
		t.Fatalf("reading the customer: %v", err)
	}
	if cust.Id != want {
		t.Fatalf("the credentials belong to customer %s, not %s; refusing to run", cust.Id, want)
	}
	if _, err := getOrgUnitByPath(ctx, c, accGuardOrgUnit); err != nil {
		t.Fatalf("the tenant has no %s org unit, which marks it as a test tenant; refusing to run: %v", accGuardOrgUnit, err)
	}
}

// providerConfig is the provider block for test configurations.
func (e *testEnv) providerConfig() string {
	if e.Fake != nil {
		return fmt.Sprintf("provider \"googleworkspace\" {\n  access_token = %q\n}\n", fake.AdminToken)
	}
	cfg := "provider \"googleworkspace\" {\n  customer_id = \"" + os.Getenv(envAccCustomerID) + "\"\n"
	if os.Getenv(EnvAccessToken) == "" {
		// Minted tokens need the data source and security label scopes too.
		cfg += fmt.Sprintf("  oauth_scopes = %s\n", hclList(accScopes))
	}
	return cfg + "}\n"
}

// accScopes is every scope the acceptance suite needs.
var accScopes = []string{
	workspace.ScopeOrgUnit, workspace.ScopeDomain, workspace.ScopeUserSchema, workspace.ScopeGroup,
	workspace.ScopeGroupsSettings, workspace.ScopeCloudIdentityGroups, workspace.ScopeCustomerReadonly,
	workspace.ScopeRoleManagementReadonly,
}

func hclList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = fmt.Sprintf("%q", s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// config prefixes HCL with the provider block.
func (e *testEnv) config(hcl string, args ...any) string {
	return e.providerConfig() + fmt.Sprintf(hcl, args...)
}

// email returns a test address in the tenant's domain.
func (e *testEnv) email(name string) string {
	return fmt.Sprintf("%s-%s@%s", e.Prefix, name, e.Domain)
}

func (e *testEnv) ctx() context.Context { return context.Background() }

func envSet(k string) bool { return os.Getenv(k) != "" }
