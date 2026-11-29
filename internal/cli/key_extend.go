package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newKeyExtend builds "key extend".
func (a *app) newKeyExtend() *cobra.Command {
	var by, until string
	cmd := &cobra.Command{
		Use:   "extend <id> (--by 30d | --until TIME)",
		Short: "Move the end of a key to a later time, in place",
		Long: `Give a key that works more time without changing it: its id, its secret, its
grants and its rules stay, so its holder does nothing. "key rotate" is the way to
renew a key and hand its holder a new secret; this only moves the end.

--by adds a length of time (a number and s, m, h, d or w, such as 30d) to the
key's present end; --until names the new end as a date (2027-01-31, midnight in
the zone times are shown in) or a time with its offset (2027-01-31T09:30:00+03:00).
The new end must be later than the present one and no further from now than the
installation's key.max-lifetime. A key that never expires, has expired, was
revoked or was rotated is refused: an extension does not bring a key back.

This needs the admin role on the installation, and the change is audited with
the new end and the one it replaces.`,
		Example: `  nopacs key extend k8Zp2QvXn5Rt --by 30d
  nopacs key extend k8Zp2QvXn5Rt --until 2027-01-31`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkKeyID(args[0]); err != nil {
				return err
			}
			if (by == "") == (until == "") {
				return fault.New(fault.Invalid, "give exactly one of --by and --until")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var ends time.Time
			if until != "" {
				if ends, err = a.parseEnd(until); err != nil {
					return err
				}
			} else {
				span, err := parseSpan(by)
				if err != nil {
					return fault.New(fault.Invalid, fmt.Sprintf("--by %q is not a length of time; use a number and s, m, h, d or w, such as 30d", output.Clean(by)))
				}
				k, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetKeyResponse, error) {
					return c.Access.GetKey(ctx, &v1.GetKeyRequest{Id: args[0]})
				})
				if err != nil {
					return err
				}
				if k.GetKey().GetExpireTime() == nil {
					return fault.New(fault.Conflict, "the key never expires, so it has no end to extend")
				}
				ends = k.GetKey().GetExpireTime().AsTime().Add(span)
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ExtendKeyResponse, error) {
				return c.Access.ExtendKey(ctx, &v1.ExtendKeyRequest{Id: args[0], ExpireTime: timestamppb.New(ends)})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "key %s now expires %s\n", output.Clean(keyLabel(res.GetKey())), a.when(res.GetKey().GetExpireTime()))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&by, "by", "", "add this length of time to the key's present end: a number and s, m, h, d or w, such as 30d")
	cmd.Flags().StringVar(&until, "until", "", "the new end: a date (2027-01-31) or a time with its offset (RFC 3339)")
	return cmd
}

// parseEnd reads the new end of a key: a date, as midnight in the zone times
// are shown in, or a full time with its offset.
func (a *app) parseEnd(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, a.env.Location); err == nil {
		return t, nil
	}
	return time.Time{}, fault.New(fault.Invalid, fmt.Sprintf("--until %q is not a time; use a date (2027-01-31) or a time with its offset (2027-01-31T09:30:00+03:00)", output.Clean(s)))
}

// grantsText is a key's roles on one line, such as "admin on the installation,
// reader on tenant lab1", or a dash for a key that holds none; at most three
// are named and the rest counted.
func grantsText(gs []*v1.Grant) string {
	if len(gs) == 0 {
		return "-"
	}
	var parts []string
	for i, g := range gs {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("and %d more", len(gs)-3))
			break
		}
		parts = append(parts, output.Role(g.GetRole())+" on "+output.Scope(g.GetScope()))
	}
	return strings.Join(parts, ", ")
}
