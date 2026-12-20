// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"
	"time"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

// A cancelled run during the 404 recheck must not drop the resource.
func TestConfirmGoneKeepsStateOnCancel(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c, err := workspace.New(context.Background(), workspace.Config{AccessToken: fake.AdminToken, AccessTokenFrom: "test"},
		workspace.WithTestEndpoint(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	c.NotFoundRecheck = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	gone, err := confirmGone(ctx, c, func(ctx context.Context) error {
		_, err := getGroup(ctx, c, "missing@example.com")
		return err
	})
	if gone || err == nil {
		t.Fatalf("gone=%v err=%v; a cancelled recheck must report an error, not a deletion", gone, err)
	}
}
