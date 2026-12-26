// Copyright 2026 Damien Stevens and contributors. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/mvanhorn/printing-press-library/library/productivity/granola/internal/granola"
	"github.com/spf13/cobra"
)

func newRecipeCoverageCmd(flags *rootFlags) *cobra.Command {
	var since, until, last string
	var limit int
	cmd := &cobra.Command{
		Use:   "coverage [recipe-slug]",
		Short: "List meetings in the window that do NOT have a named panel applied",
		Long: `For each meeting in the window, calls /v1/get-document-panels and
emits ndjson for meetings where the slug is missing.

A meeting whose panels cannot be read is emitted with an "error" field instead
of "missing_recipe", and the command exits non-zero. Without a usable session
the command stops at the first meeting.`,
		Annotations: map[string]string{
			"mcp:read-only": "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			if dryRunOK(flags) {
				return nil
			}
			slug := args[0]
			from, to, err := parseTimeWindow(last, since, until)
			if err != nil {
				return usageErr(err)
			}
			// PATCH(dual-path-store-read): the meeting list comes from the
			// store first, cache second. The panel lookup below stays
			// live-only — the store has no panel table.
			c, err := openGranolaRead(cmd.Context())
			if err != nil {
				return err
			}
			defer c.Close()
			ids := selectDocsInWindow(c, from, to, limit)
			ic, err := granola.NewInternalClient()
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			failed := 0
			var firstErr error
			for _, id := range ids {
				d := c.DocumentByID(id)
				panels, err := ic.GetDocumentPanels(id)
				if errors.Is(err, granola.ErrNoSession) {
					return authErr(err)
				}
				if err != nil {
					failed++
					if firstErr == nil {
						firstErr = err
					}
					_ = emitNDJSONLine(w, map[string]any{
						"id":         id,
						"title":      d.Title,
						"started_at": d.CreatedAt,
						"error":      err.Error(),
					})
					continue
				}
				if _, has := panels[slug]; has {
					continue
				}
				_ = emitNDJSONLine(w, map[string]any{
					"id":             id,
					"title":          d.Title,
					"started_at":     d.CreatedAt,
					"missing_recipe": slug,
				})
			}
			if failed > 0 {
				return apiErr(fmt.Errorf("panel lookup failed for %d of %d meetings: %w", failed, len(ids), firstErr))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "Start date")
	cmd.Flags().StringVar(&until, "until", "", "End date")
	cmd.Flags().StringVar(&last, "last", "", "Time window")
	cmd.Flags().IntVar(&limit, "limit", 0, "Cap meetings checked")
	return cmd
}

// Ensure time/fmt referenced.
var (
	_ = time.Now
	_ = fmt.Sprintf
)
