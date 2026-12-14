// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package image_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// A lookup by name sees system and synced images, which the API's own default
// filter (User) hides. The image is picked from the appliance's system images
// through the SDK, so the test names nothing appliance-specific and skips
// where there is none; filter_type = "User" then shows the old blindness.
func TestAccMorpheusImageDatasourceFindsSystemImage(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	name, imageType, id := aSystemImage(t)

	providerConfig := testhelpers.ProviderBlock()

	found := fmt.Sprintf(`
data "hpe_morpheus_image" "system" {
  name       = %q
  image_type = %q
}
`, name, imageType)

	hidden := fmt.Sprintf(`
data "hpe_morpheus_image" "user_only" {
  name        = %q
  image_type  = %q
  filter_type = "User"
}
`, name, imageType)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + found,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.hpe_morpheus_image.system", "id", strconv.FormatInt(id, 10)),
					resource.TestCheckResourceAttr("data.hpe_morpheus_image.system", "name", name),
					resource.TestCheckResourceAttr("data.hpe_morpheus_image.system", "system_image", "true"),
				),
			},
			{
				Config:      providerConfig + hidden,
				ExpectError: regexp.MustCompile(`no image found`),
			},
		},
	})
}

// aSystemImage returns the name, type and id of a system image whose name is
// unique among the appliance's system images of its type, skipping the test
// when there is none.
func aSystemImage(t *testing.T) (name, imageType string, id int64) {
	t.Helper()

	ctx := context.Background()

	client, err := testhelpers.NewClientForServer(ctx, "")
	if err != nil {
		t.Fatalf("creating the API client: %s", err)
	}

	rs, httpResp, err := client.LibraryAPI.ListVirtualImages(ctx).FilterType("System").Max(1000).Execute()
	if err != nil || rs == nil {
		t.Fatalf("listing system images: %v (%v)", err, httpResp)
	}

	// Count by name and type, so a name two system images share is skipped.
	type key struct{ name, imageType string }

	counts := make(map[key]int, len(rs.VirtualImages))
	for _, img := range rs.VirtualImages {
		if img.Name != nil && img.ImageType != nil {
			counts[key{*img.Name, *img.ImageType}]++
		}
	}

	for _, img := range rs.VirtualImages {
		if img.Name == nil || img.ImageType == nil || img.Id == nil {
			continue
		}

		if counts[key{*img.Name, *img.ImageType}] == 1 {
			return *img.Name, *img.ImageType, *img.Id
		}
	}

	t.Skip("the appliance has no system image with a name unique for its type; nothing to look up")

	return "", "", 0
}
