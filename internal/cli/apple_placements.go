package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/nikeee/store-cli/internal/apple"
	"github.com/nikeee/store-cli/internal/clierr"
	"github.com/nikeee/store-cli/internal/media"
	"github.com/nikeee/store-cli/internal/metadata"
)

func newApplePlacementsCmd(Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "placements",
		Short: "Set the header and search results images of the product page",
	}
	makeGroup(cmd)
	cmd.AddCommand(newApplePlacementsListCmd(), newApplePlacementsSetCmd(), newApplePlacementsDeleteCmd())
	return cmd
}

func newApplePlacementsListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list [--locale <l>] [--version <v>]",
		Short: "List the header and search results images of a version",
		Long: "Lists per locale which asset library image the product page header and the search results show.\n" +
			"Without --version: the editable version if there is one, else the live one.\n" +
			"Result: [CreativePlacement]",
		Example: "  store apple placements list --locale de-DE",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, app, err := appleService(cmd)
			if err != nil {
				return err
			}
			v, err := listingVersion(cmd, svc, app)
			if err != nil {
				return err
			}
			locale, _ := cmd.Flags().GetString("locale")
			list, err := svc.ListPlacements(cmd.Context(), v, locale)
			if err != nil {
				return err
			}
			return emit(cmd, list)
		},
	}
	cmd.Flags().String("locale", "", "only this locale")
	addListingVersionFlag(cmd)
	return cmd
}

func newApplePlacementsSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <header|search> --locale <l> (<png|jpeg> | --asset <id>) [--version <v>]",
		Short: "Show an image as header or search results image of one locale",
		Long: "Makes the header (product page header, 3840x1646 PNG) or the search results image (3:2, 1920x1280 to\n" +
			"3840x2560) of one locale show an image of the asset library; a 5244x2950 PNG fits both. The image\n" +
			"is a file or --asset <id>. A file is checked locally, then found in the library by its MD5, or\n" +
			"uploaded (see assets upload; --timeout is the time for that). If the placement already shows that\n" +
			"image, nothing happens. Otherwise the old placement is deleted and a new one created (Apple cannot\n" +
			"change one); the old image stays in the library. The placement groups come from Apple's reference\n" +
			"data for the image's spec; an image that fits none is an error before anything changes. Apple accepts\n" +
			"changes only on an editable version. With --dry-run the result is the planned Plan.\n" +
			"Result: [CreativePlacement]",
		Example: "  store apple placements set header --locale de-DE store/de-DE/header.png\n" +
			"  store apple placements set search --locale en-US --asset 6f0c2a4e-...",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlags(cmd, "locale"); err != nil {
				return err
			}
			c, err := apple.CreativeByName(args[0])
			if err != nil {
				return err
			}
			asset, _ := cmd.Flags().GetString("asset")
			o := apple.PlacementSet{Creative: c, AssetID: asset, DryRun: dryRun(cmd)}
			if len(args) == 2 {
				o.Path = args[1]
			}
			if (o.Path == "") == (asset == "") {
				return clierr.Usagef("give either a file or --asset")
			}
			if o.Timeout, _ = cmd.Flags().GetDuration("timeout"); o.Timeout <= 0 {
				return clierr.Usagef("invalid --timeout %s (must be positive)", o.Timeout)
			}
			if o.Path != "" {
				if err := media.ValidateAppleCreative(o.Path, c); err != nil {
					return err
				}
			}
			o.Locale, _ = cmd.Flags().GetString("locale")
			svc, app, err := appleService(cmd)
			if err != nil {
				return err
			}
			v, err := listingVersion(cmd, svc, app)
			if err != nil {
				return err
			}
			res, change, err := svc.SetPlacement(cmd.Context(), app, v, o)
			if err != nil {
				return err
			}
			if o.DryRun {
				return emit(cmd, metadata.Plan{Changes: []metadata.Change{change}})
			}
			return emit(cmd, res)
		},
	}
	cmd.Flags().String("locale", "", "locale, e.g. en-US (required)")
	cmd.Flags().String("asset", "", "ID of an image in the asset library, instead of a file")
	cmd.Flags().Duration("timeout", 10*time.Minute, "how long an upload may take until Apple processed it, e.g. 90s, 10m, 1h")
	addListingVersionFlag(cmd)
	addDryRun(cmd)
	return cmd
}

func newApplePlacementsDeleteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <header|search> --locale <l> [--version <v>]",
		Short: "Remove the header or search results image of one locale",
		Long: "Deletes the placement; the image stays in the asset library. No placement is a skip (exit 0). With\n" +
			"--dry-run the result is the planned Plan.\n" +
			"Result: PlacementsDeleted",
		Example: "  store apple placements delete search --locale en-US",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlags(cmd, "locale"); err != nil {
				return err
			}
			c, err := apple.CreativeByName(args[0])
			if err != nil {
				return err
			}
			svc, app, err := appleService(cmd)
			if err != nil {
				return err
			}
			v, err := listingVersion(cmd, svc, app)
			if err != nil {
				return err
			}
			locale, _ := cmd.Flags().GetString("locale")
			dry := dryRun(cmd)
			res, change, err := svc.DeletePlacements(cmd.Context(), v, locale, c, dry)
			if err != nil {
				return err
			}
			if dry {
				return emit(cmd, metadata.Plan{Changes: []metadata.Change{change}})
			}
			return emit(cmd, res)
		},
	}
	cmd.Flags().String("locale", "", "locale, e.g. en-US (required)")
	addListingVersionFlag(cmd)
	addDryRun(cmd)
	return cmd
}
