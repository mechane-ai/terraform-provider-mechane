package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

var registryGuestPattern = regexp.MustCompile(`^registry\.cloudflare\.com/([a-f0-9]{32})/([a-z0-9]+(?:[._-][a-z0-9]+)*)@(sha256:[a-f0-9]{64})$`)

// A retained Cloudflare image can supply the guest when the release archive
// is absent. A changed reference still requires the qualified archive.
func (r *workerReleaseResource) canReuseQualifiedGuest(ctx context.Context, root string, entry qualifiedFile, plan, state workerReleaseModel, manifest workerReleaseManifest) bool {
	guest := manifest.Guest
	if entry.Path != "mechane-guest-v"+manifest.Version+".oci.tar" ||
		guest.URL != "https://github.com/"+manifest.Repository+"/releases/download/v"+manifest.Version+"/"+entry.Path ||
		entry.SHA256 != guest.SHA256 || !workerSHA256Pattern.MatchString(entry.SHA256) ||
		entry.Bytes != guest.Bytes || entry.Bytes <= 0 {
		return false
	}
	if _, err := os.Lstat(filepath.Join(root, entry.Path)); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	// State pins the manifest that established the previous archive's identity.
	if !state.ReleaseManifestSHA256.Equal(plan.ReleaseManifestSHA256) {
		retained := state
		retained.ReleaseManifestFile = types.StringValue(filepath.Join(root, "retained-guest-installation.json"))
		prior, err := readWorkerManifest(retained)
		if err != nil || prior.Guest.SHA256 != guest.SHA256 ||
			prior.Guest.Bytes != guest.Bytes || prior.Guest.Digest != guest.Digest {
			return false
		}
	}
	reference := configuredGuest(ctx, plan)
	if reference == "" || reference != configuredGuest(ctx, state) ||
		!state.AccountID.Equal(plan.AccountID) || !state.WorkerName.Equal(plan.WorkerName) {
		return false
	}
	pieces := registryGuestPattern.FindStringSubmatch(reference)
	if len(pieces) == 0 || pieces[1] != plan.AccountID.ValueString() || pieces[3] != guest.Digest {
		return false
	}
	image := imageModel{
		AccountID: types.StringValue(pieces[1]), Repository: types.StringValue(pieces[2]), Digest: types.StringValue(pieces[3]),
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resource := containerImageResource{client: r.client}
	found, err := resource.readImage(ctx, image)
	return err == nil && found
}

func configuredGuest(ctx context.Context, model workerReleaseModel) string {
	var bindings []workerBindingModel
	if diagnostics := model.Bindings.ElementsAs(ctx, &bindings, false); diagnostics.HasError() {
		return ""
	}
	for _, binding := range bindings {
		if binding.Name.ValueString() == "MECHANE_CONTAINER_IMAGE" && binding.Type.ValueString() == "plain_text" {
			return binding.Text.ValueString()
		}
	}
	return ""
}
