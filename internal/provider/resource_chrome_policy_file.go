// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	cp "google.golang.org/api/chromepolicy/v1"
	"google.golang.org/api/googleapi"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure  = &chromePolicyFileResource{}
	_ resource.ResourceWithModifyPlan = &chromePolicyFileResource{}
)

// NewChromePolicyFileResource returns googleworkspace_chrome_policy_file.
func NewChromePolicyFileResource() resource.Resource { return &chromePolicyFileResource{} }

type chromePolicyFileResource struct {
	client *workspace.Client
}

type chromePolicyFileModel struct {
	ID          types.String   `tfsdk:"id"`
	FilePath    types.String   `tfsdk:"file_path"`
	PolicyField types.String   `tfsdk:"policy_field"`
	FileHash    types.String   `tfsdk:"file_hash"`
	DownloadURI types.String   `tfsdk:"download_uri"`
	UploadTime  types.String   `tfsdk:"upload_time"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

func (r *chromePolicyFileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_chrome_policy_file"
}

func (r *chromePolicyFileResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A file uploaded for a Chrome policy field, such as a wallpaper image. Use `download_uri` " +
			"in the policy's value. The plan hashes the local file, so changed content uploads a new file. Google can't " +
			"delete uploaded files or read them back, so destroying this only removes it from the state, and it can't " +
			"be imported. Needs `chrome.management.policy`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The download URI.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"file_path": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Path to the local file.",
			},
			"policy_field": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The policy field the file is for, such as `chrome.users.Wallpaper.wallpaperImage`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"file_hash": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "SHA-256 of the uploaded content. A different hash at plan time uploads the file again; a file " +
					"that doesn't exist yet at plan time is hashed at apply.",
			},
			"download_uri": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Where Google serves the file; use it in the policy value.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"upload_time": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the file was uploaded, in RFC 3339 format.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true}),
		},
	}
}

func (r *chromePolicyFileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *chromePolicyFileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan chromePolicyFileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	exists := !req.State.Raw.IsNull()
	sum, err := "", error(nil)
	if !plan.FilePath.IsUnknown() {
		sum, err = fileSHA256(plan.FilePath.ValueString())
	}
	if plan.FilePath.IsUnknown() || errors.Is(err, fs.ErrNotExist) {
		// The file isn't there yet (created in this apply, or its path isn't
		// known): hash it at apply, uploading it again if it already was.
		if exists {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("file_hash"), types.StringUnknown())...)
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("file_hash"))
		}
		return
	}
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("file_path"), "Can't read the policy file", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("file_hash"), sum)...)
	if req.State.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_chrome_policy_file", workspace.OpChromeUploadFile)
		return
	}
	var state chromePolicyFileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if state.FileHash.ValueString() != sum {
		// New content uploads a new file; Google can't replace one in place.
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("file_hash"))
	}
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (r *chromePolicyFileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan chromePolicyFileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	p := plan.FilePath.ValueString()
	contentType := mime.TypeByExtension(filepath.Ext(p))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	sum, err := fileSHA256(p)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("file_path"), "Can't read the policy file", err.Error())
		return
	}
	if !plan.FileHash.IsUnknown() && sum != plan.FileHash.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("file_path"), "The policy file changed during the apply",
			"Its content no longer matches the plan. Run plan again.")
		return
	}
	plan.FileHash = types.StringValue(sum)
	if err := c.WaitChromeWrite(ctx); err != nil {
		resp.Diagnostics.AddError("Uploading "+p+" timed out", err.Error())
		return
	}
	var uri string
	err = c.Call(ctx, workspace.OpChromeUploadFile, workspace.Insert, func(ctx context.Context) error {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		out, err := c.ChromePolicy.Media.Upload(chromeCustomer(c), &cp.GoogleChromePolicyVersionsV1UploadPolicyFileRequest{
			PolicyField: plan.PolicyField.ValueString(),
		}).Media(f, googleapi.ContentType(contentType)).Context(ctx).Do()
		if err != nil {
			return err
		}
		uri = out.DownloadUri
		return nil
	})
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Uploading "+p+" failed", err)
		return
	}
	plan.ID = types.StringValue(uri)
	plan.DownloadURI = types.StringValue(uri)
	plan.UploadTime = types.StringValue(time.Now().UTC().Format(time.RFC3339))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read keeps the state: Google can't read uploaded files back. Changes to
// the local file show up at plan time through file_hash.
func (r *chromePolicyFileResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {
}

// Update records a moved file or new timeouts; a content change replaces.
func (r *chromePolicyFileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state chromePolicyFileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.FilePath, state.Timeouts = plan.FilePath, plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete only forgets the file; Google has no delete for uploaded files.
func (r *chromePolicyFileResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}
