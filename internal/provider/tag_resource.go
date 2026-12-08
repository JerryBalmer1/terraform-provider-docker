package provider

// Pass 3 Lane C: docker_tag. ImageTag on create; refresh compares the
// target tag's image ID with the source image's; destroy untags the target
// reference only (ImageRemove on the tag, never by ID, so the source image
// and its other tags stay).

import (
	"context"
	"fmt"
	"strings"

	"github.com/distribution/reference"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/client"
)

var (
	_ resource.Resource                   = (*tagResource)(nil)
	_ resource.ResourceWithConfigure      = (*tagResource)(nil)
	_ resource.ResourceWithValidateConfig = (*tagResource)(nil)
	_ resource.ResourceWithImportState    = (*tagResource)(nil)
	_ resource.ResourceWithIdentity       = (*tagResource)(nil)
)

// NewTagResource is the docker_tag constructor.
func NewTagResource() resource.Resource { return &tagResource{} }

type tagResource struct {
	pd *providerData
}

type tagResourceModel struct {
	ID            types.String `tfsdk:"id"`
	SourceImage   types.String `tfsdk:"source_image"`
	TargetImage   types.String `tfsdk:"target_image"`
	SourceImageID types.String `tfsdk:"source_image_id"`
	ImageRef      types.String `tfsdk:"image_ref"`
	RepoDigests   types.List   `tfsdk:"repo_digests"`
	Triggers      types.Map    `tfsdk:"triggers"`
	contractEngineTag
}

// tagItem is the inventory item of docker_tag.
const tagItem = "engine:tag"

func (r *tagResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tag"
}

func (r *tagResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Version: 1, // Pass 6c: structured outputs changed shape (state_upgrade_p6c_z.go)
		MarkdownDescription: "Adds a tag to an image already on the provider's daemon, like `docker tag SOURCE TARGET`. " +
			"Create calls `ImageTag`; refresh inspects `target_image` and plans a re-tag when the tag is gone or now points at a different " +
			"image than `source_image`. Destroy untags `target_image` only (`ImageRemove` on the tag, never by ID); when it is the image's " +
			"only tag it is left in place with a warning, so the source image is never removed. Every argument forces a new resource.",
		Attributes: contractAddResourceAttributes(map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "ID (`sha256:...`) of the tagged image, the image `source_image` resolved to.",
				PlanModifiers:       keep,
			},
			"image_ref": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The new tag in normalized `registry/repository:tag` form (implicit `latest` added).",
				PlanModifiers:       keep,
			},
			"repo_digests": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Repository digest references (`repo@sha256:...`) the daemon knows for the tagged image (`RepoDigests`).",
			},
			"triggers": schema.MapAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Arbitrary string map; any change re-applies the tag (for example after `source_image` was rebuilt under the same name). " +
					"Forces replacement.",
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"source_image": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Existing image to tag: a name, `name:tag`, or image ID (e.g. a `docker_image`'s `id`). Forces replacement.",
				PlanModifiers:       replace,
			},
			"target_image": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "New reference, `repository[:tag]` (no tag means `latest`), e.g. `registry.example.com/app:1.0`. Forces replacement.",
				PlanModifiers:       replace,
			},
			"source_image_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "ID (`sha256:...`) of the image `source_image` resolved to when the tag was set.",
				PlanModifiers:       keep,
			},
		}, tagItem),
	}
}

// IdentitySchema: a tag alias is identified by the pair it was created from
// (the image ID alone cannot tell two tags of one image apart, and the source
// reference cannot be recovered from the daemon).
func (r *tagResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"source_image": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "The source_image argument: an existing image name, name:tag, or image ID.",
			},
			"target_image": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "The target_image argument: the tag that was added.",
			},
		},
	}
}

func tagSetIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, src, tgt string) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	var diags diag.Diagnostics
	diags.Append(identity.SetAttribute(ctx, path.Root("source_image"), src)...)
	diags.Append(identity.SetAttribute(ctx, path.Root("target_image"), tgt)...)
	return diags
}

// ImportState takes "SOURCE_IMAGE,TARGET_IMAGE" (neither reference contains a
// comma) or an identity with source_image and target_image. Read then checks
// that target_image exists and points at the image source_image names.
func (r *tagResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var src, tgt string
	if req.ID != "" {
		var ok bool
		src, tgt, ok = strings.Cut(req.ID, ",")
		if !ok || strings.TrimSpace(src) == "" || strings.TrimSpace(tgt) == "" || strings.Contains(tgt, ",") {
			resp.Diagnostics.AddError("Invalid import ID",
				fmt.Sprintf("want \"SOURCE_IMAGE,TARGET_IMAGE\" (for example \"alpine:3.20,registry.example.com/alpine:mirror\"), got %q", req.ID))
			return
		}
		src, tgt = strings.TrimSpace(src), strings.TrimSpace(tgt)
	} else if req.Identity != nil {
		var s, t types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("source_image"), &s)...)
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("target_image"), &t)...)
		if resp.Diagnostics.HasError() {
			return
		}
		src, tgt = s.ValueString(), t.ValueString()
	}
	if src == "" || tgt == "" {
		resp.Diagnostics.AddError("Invalid import ID", "an import ID \"SOURCE_IMAGE,TARGET_IMAGE\" or an identity with source_image and target_image is required")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("source_image"), src)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("target_image"), tgt)...)
	resp.Diagnostics.Append(tagSetIdentity(ctx, resp.Identity, src, tgt)...)
}

func (r *tagResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.pd = providerDataFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *tagResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m tagResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if t, ok := knownString(m.TargetImage); ok {
		if _, err := tagNormalizeTarget(t); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("target_image"), "Invalid target_image", err.Error())
		}
		if s, ok := knownString(m.SourceImage); ok && s == t {
			resp.Diagnostics.AddAttributeError(path.Root("target_image"), "target_image equals source_image",
				"Tagging an image with its own reference does nothing, and destroy would untag the source.")
		}
	}
}

// tagNormalizeTarget validates ref as a taggable reference (no digest) and
// returns its familiar form with the default tag added.
func tagNormalizeTarget(ref string) (string, error) {
	named, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return "", fmt.Errorf("%q: %w", ref, err)
	}
	if _, ok := named.(reference.Digested); ok {
		return "", fmt.Errorf("%q: a tag cannot contain a digest", ref)
	}
	return reference.FamiliarString(reference.TagNameOnly(named)), nil
}

func (r *tagResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan tagResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || r.pd == nil {
		return
	}
	src, tgt := plan.SourceImage.ValueString(), plan.TargetImage.ValueString()
	insp, err := r.pd.Client.ImageInspect(ctx, src)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("source_image"), "Cannot find source image", fmt.Sprintf("%s: %v", src, err))
		return
	}
	if _, err := r.pd.Client.ImageTag(ctx, client.ImageTagOptions{Source: insp.ID, Target: tgt}); err != nil {
		resp.Diagnostics.AddError("Cannot tag image", fmt.Sprintf("%s -> %s: %v", src, tgt, err))
		return
	}
	plan.SourceImageID = types.StringValue(insp.ID)
	plan.ID = types.StringValue(insp.ID)
	resp.Diagnostics.Append(tagFillOutputs(ctx, r.pd, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(tagSetIdentity(ctx, resp.Identity, src, tgt)...)
}

// tagCurrent reports whether target still points at the image source names
// (falling back to the recorded ID when source itself is gone).
func tagCurrent(ctx context.Context, pd *providerData, m tagResourceModel) (bool, string, error) {
	want := m.SourceImageID.ValueString()
	if insp, err := pd.Client.ImageInspect(ctx, m.SourceImage.ValueString()); err == nil {
		want = insp.ID
	} else if !isNotFound(err) {
		return false, "", err
	}
	tgt, err := pd.Client.ImageInspect(ctx, m.TargetImage.ValueString())
	if isNotFound(err) {
		return false, want, nil
	}
	if err != nil {
		return false, "", err
	}
	return tgt.ID == want, want, nil
}

func (r *tagResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state tagResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.pd == nil {
		return
	}
	ok, want, err := tagCurrent(ctx, r.pd, state)
	if err != nil {
		resp.Diagnostics.AddError("Cannot inspect images", err.Error())
		return
	}
	if !ok {
		// Gone or pointing elsewhere: drop from state so the next apply re-tags.
		resp.State.RemoveResource(ctx)
		return
	}
	if state.SourceImageID.ValueString() == "" {
		state.SourceImageID = types.StringValue(want) // imported: only source_image and target_image were known
	}
	if state.ID.ValueString() != state.SourceImageID.ValueString() && state.SourceImageID.ValueString() != "" {
		state.ID = state.SourceImageID // state written before Pass 5: id was "<image id>.<target>"
	}
	resp.Diagnostics.Append(tagFillOutputs(ctx, r.pd, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(tagSetIdentity(ctx, resp.Identity, state.SourceImage.ValueString(), state.TargetImage.ValueString())...)
}

func (r *tagResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every argument forces replacement; nothing to do in place.
	var plan, st tagResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &st)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID, plan.SourceImageID, plan.ImageRef, plan.RepoDigests = st.ID, st.SourceImageID, st.ImageRef, st.RepoDigests
	plan.contractEngineTag = st.contractEngineTag
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(tagSetIdentity(ctx, resp.Identity, plan.SourceImage.ValueString(), plan.TargetImage.ValueString())...)
}

func (r *tagResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state tagResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.pd == nil {
		return
	}
	kept, err := tagRemove(ctx, r.pd, state)
	if err != nil {
		resp.Diagnostics.AddError("Cannot remove tag", err.Error())
		return
	}
	if kept {
		resp.Diagnostics.AddWarning("Tag left in place",
			fmt.Sprintf("%s is the only tag of image %s; removing it would delete the source image, so it was kept. "+
				"Remove it with `docker rmi` if that is intended.", state.TargetImage.ValueString(), state.SourceImageID.ValueString()))
	}
}

// tagRemove untags target_image when it still points at the image this
// resource tagged. It never removes by ID and never touches source_image:
// when target_image is the image's only tag (ImageRemove would then delete
// the image itself) it is kept and kept=true is returned.
func tagRemove(ctx context.Context, pd *providerData, m tagResourceModel) (kept bool, err error) {
	tgt := m.TargetImage.ValueString()
	if tgt == "" || tgt == m.SourceImage.ValueString() {
		return false, nil
	}
	insp, err := pd.Client.ImageInspect(ctx, tgt)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if id := m.SourceImageID.ValueString(); id != "" && insp.ID != id {
		return false, nil // someone re-pointed the tag; it is no longer ours
	}
	if !tagHasOtherTag(insp.RepoTags, tgt) {
		return true, nil
	}
	_, err = pd.Client.ImageRemove(ctx, tgt, client.ImageRemoveOptions{Force: false, PruneChildren: false})
	if err != nil && !isNotFound(err) {
		return false, fmt.Errorf("%s: %w", tgt, err)
	}
	return false, nil
}

// tagHasOtherTag reports whether tags holds a reference other than target.
func tagHasOtherTag(tags []string, target string) bool {
	want, err := tagNormalizeTarget(target)
	if err != nil {
		want = target
	}
	for _, t := range tags {
		n, err := tagNormalizeTarget(t)
		if err != nil {
			n = t
		}
		if n != want {
			return true
		}
	}
	return false
}

// tagFillOutputs fills image_ref, repo_digests and the contract outputs from
// GET /images/{target}/json.
func tagFillOutputs(ctx context.Context, pd *providerData, m *tagResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	tgt := m.TargetImage.ValueString()
	m.ImageRef = stringOrNull(imgNormalizedRef(tgt))
	insp, raw, err := imgInspectRaw(ctx, pd, tgt, false)
	if err != nil {
		diags.AddError("Cannot inspect tag", fmt.Sprintf("%s: %v", tgt, err))
		m.RepoDigests = types.ListNull(types.StringType)
		m.contractSetNull()
		return diags
	}
	m.RepoDigests = stringListValue(insp.RepoDigests, false)
	diags.Append(m.contractFill(ctx, pd, contractFillInput{Raw: map[string][]byte{"inspect_json": raw}})...)
	return diags
}
