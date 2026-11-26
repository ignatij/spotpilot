package commands

import (
	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/app"
	"github.com/ignatij/spotpilot/internal/config"
	"github.com/ignatij/spotpilot/internal/output"
)

func newLoginCmd(flags *rootFlags, cfgFor func() (config.Config, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Authenticate with Spotify",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cfgFor()
			if err != nil {
				return cmdErr("login", err)
			}

			deps, err := buildDeps(cfg)
			if err != nil {
				return cmdErr("login", err)
			}

			ctx := cmd.Context()
			ctx, cancel := withLoginTimeout(ctx, cfg)
			defer cancel()

			loginUC := app.NewLogin(deps.store, deps.loginPerformer)
			res, err := loginUC.Run(ctx, app.LoginInput{})
			if err != nil {
				return cmdErr("login", err)
			}

			r := renderer(cmd, flags)
			msg := "Logged in to Spotify"
			if res.AlreadyLoggedIn {
				msg = "Already logged in"
			}
			return r.Render(output.Envelope{
				OK:      true,
				Command: "login",
				State:   output.StateOK,
				Message: msg,
			})
		},
	}
}
