package invites

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// Usage is printed for "gateway invite" without a valid subcommand.
const Usage = `Usage: gateway invite <command>

  create [-days N] [-count N] [-note TEXT]
        New single-use sign-up codes. -days 1 to 90 (default 7),
        -count 1 to 20 (default 1). Each code is shown once; only its hash is kept.
  list  Every invite with its status (open, used, revoked, expired).
  revoke CODE|ID
        Close an open invite, by its code or by the id from "list".

Needs POSTGRES_DSN. On the server:
  docker compose exec gateway-go /app/gateway invite create -note "for Dana"
`

// ErrUsage means the arguments were wrong; the caller prints Usage.
var ErrUsage = errors.New("invalid arguments")

// Run carries out one invite command. args are the words after "invite".
func Run(ctx context.Context, db DB, args []string, out io.Writer) error {
	if len(args) == 0 {
		return ErrUsage
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("invite create", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		days := fs.Int("days", int(DefaultTTL.Hours()/24), "")
		count := fs.Int("count", 1, "")
		note := fs.String("note", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return ErrUsage
		}
		if *count < 1 || *count > 20 {
			return fmt.Errorf("-count must be between 1 and 20")
		}
		ttl := time.Duration(*days) * 24 * time.Hour
		for n := 0; n < *count; n++ {
			code, inv, err := Create(ctx, db, ttl, *note)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s  expires %s  id %s\n", code, inv.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"), inv.ID[:8])
		}
		return nil
	case "list":
		if len(args) > 1 {
			return ErrUsage
		}
		list, err := List(ctx, db)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No invites yet.")
			return nil
		}
		now := time.Now()
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tENDS\tSTATUS\tCREATED\tEXPIRES\tUSED BY\tNOTE")
		for _, i := range list {
			fmt.Fprintf(tw, "%s\t…%s\t%s\t%s\t%s\t%s\t%s\n",
				i.ID[:8], i.Hint, i.Status(now),
				i.CreatedAt.UTC().Format("2006-01-02"), i.ExpiresAt.UTC().Format("2006-01-02"),
				dash(i.UsedBy), dash(i.Note))
		}
		return tw.Flush()
	case "revoke":
		if len(args) != 2 {
			return ErrUsage
		}
		inv, err := Revoke(ctx, db, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Revoked invite %s (…%s).\n", inv.ID[:8], inv.Hint)
		return nil
	}
	return ErrUsage
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
