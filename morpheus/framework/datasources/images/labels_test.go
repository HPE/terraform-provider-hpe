// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package images_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// Labels are filtered by the API, which takes several: labels_set matches an
// image carrying any of the labels given, all_labels_set only an image
// carrying every one, and the deprecated labels string stands for a list of
// one. The image is created here with a random label, so each lookup has
// exactly one image to find and the negatives none. The image is created
// first, so the lookups that name only its label read after it exists.
func TestAccMorpheusImagesDataSourceByLabels(t *testing.T) {
	defer testhelpers.RecordResult(t)

	t.Parallel()

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	name := acctest.RandomWithPrefix(t.Name())
	label := acctest.RandomWithPrefix("label")

	providerConfig := testhelpers.ProviderBlock()

	imageConfig := fmt.Sprintf(`
data "hpe_morpheus_storage_bucket" "local" {
  name = %q
}

resource "hpe_morpheus_image" "labelled" {
  name                = %q
  image_type          = "qcow2"
  url                 = "https://dl-cdn.alpinelinux.org/alpine/v3.22/releases/cloud/generic_alpine-3.22.2-x86_64-bios-cloudinit-r0.qcow2"
  storage_provider_id = data.hpe_morpheus_storage_bucket.local.id
  visibility          = "private"
  labels              = [%q]
}
`, testhelpers.ImageStorageBucket("Local Storage"), name, label)

	lookupsConfig := fmt.Sprintf(`
# Any of several labels matches; the image carries only the first.
data "hpe_morpheus_images" "any_of" {
  labels_set = [%[1]q, "%[1]s-other"]
}

# Every label given must be present: the one it carries alone qualifies.
data "hpe_morpheus_images" "all_of" {
  all_labels_set = [%[1]q]
}

# The deprecated string form stands for a list of one.
data "hpe_morpheus_images" "deprecated_string" {
  labels = %[1]q
}

# Requiring a label the image does not carry alongside one it does.
data "hpe_morpheus_images" "missing_one_of_all" {
  all_labels_set = [%[1]q, "%[1]s-other"]
}

data "hpe_morpheus_images" "wrong_label" {
  labels_set = ["%[1]s-other"]
}
`, label)

	// labels and labels_set are the same API filter: one or the other.
	conflictConfig := fmt.Sprintf(`
data "hpe_morpheus_images" "both_forms" {
  labels     = %[1]q
  labels_set = [%[1]q]
}
`, label)

	ds := "data.hpe_morpheus_images."
	image := "hpe_morpheus_image.labelled"

	// found checks that the lookup returned the labelled image and nothing else.
	found := func(addr string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "images.#", "1"),
			resource.TestCheckResourceAttrPair(addr, "images.0.id", image, "id"),
			resource.TestCheckResourceAttr(addr, "images.0.labels.#", "1"),
			resource.TestCheckResourceAttr(addr, "images.0.labels.0", label),
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + imageConfig,
			},
			// Before the lookups, so the last step's configuration -- which the
			// destroy at the end runs with -- is a valid one.
			{
				Config:      providerConfig + imageConfig + conflictConfig,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: providerConfig + imageConfig + lookupsConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					found(ds+"any_of"),
					found(ds+"all_of"),
					found(ds+"deprecated_string"),
					resource.TestCheckResourceAttr(ds+"missing_one_of_all", "images.#", "0"),
					resource.TestCheckResourceAttr(ds+"wrong_label", "images.#", "0"),
				),
			},
		},
	})
}
