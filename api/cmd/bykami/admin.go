package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/adminauth"
	"github.com/bhaktiyudha/bykami/api/internal/store"
)

// adminCmd manages operator credentials for the console.
//
// The CLI can bootstrap the first manager before anyone signs in.
//
//	bykami admin password add kasir-1
//	bykami admin password list
//	bykami admin password rm kasir-1
//	bykami admin password manage kasir-1
//	bykami admin password unmanage kasir-1
func adminCmd(dsn, adminPhones string, args []string) error {
	if len(args) < 2 || (args[0] != "password" && args[0] != "google") {
		return errors.New("admin: want password or google and a subcommand")
	}
	group := args[0]
	args = args[1:]
	db, err := store.Open(dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	registry := adminauth.New(db, nil)
	ctx := context.Background()

	if group == "google" {
		switch {
		case len(args) == 1 && args[0] == "preview":
			return adminPreview(ctx, db)
		case len(args) == 3 && args[0] == "invite":
			return registry.InviteGoogle(ctx, args[1], args[2], "cli")
		case len(args) == 3 && args[0] == "email" && args[2] != "":
			email := args[2]
			if email == "-" {
				email = ""
			}
			return registry.SetEmail(ctx, args[1], email, "cli")
		default:
			return errors.New("admin google: want invite <label> <email>, email <label> <email|-> or preview")
		}
	}
	switch args[0] {
	case "add":
		if len(args) != 2 {
			return errors.New("admin password add: want <label>")
		}
		pw, err := registry.Add(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("Added %q.\n\n", args[1])
		fmt.Printf("Password:  %s\n\n", pw)
		fmt.Printf("This password will never be shown again. Anyone who reads it has\n")
		fmt.Printf("full access to the console. Write it down, give it to the operator,\n")
		fmt.Printf("and then forget it.\n")
		return nil

	case "list":
		if len(args) != 1 {
			return errors.New("admin password list: takes no arguments")
		}
		return adminList(ctx, registry)

	case "rm":
		if len(args) != 2 {
			return errors.New("admin password rm: want <label>")
		}
		if err := registry.Remove(ctx, args[1]); err != nil {
			return err
		}
		fmt.Printf("%q disabled. Their sessions stop working on the next request.\n", args[1])
		fmt.Printf("Re-enable Absensi credentials in Operators. Console credentials require a new invitation.\n")
		return nil

	case "manage":
		if len(args) != 2 {
			return errors.New("admin password manage: want <label>")
		}
		if err := registry.SetManage(ctx, args[1]); err != nil {
			return err
		}
		fmt.Printf("%q can now manage operators.\n", args[1])
		return nil

	case "unmanage":
		if len(args) != 2 {
			return errors.New("admin password unmanage: want <label>")
		}
		if err := registry.UnsetManage(ctx, args[1]); err != nil {
			return err
		}
		fmt.Printf("%q no longer has a permanent console manager grant.\n", args[1])
		return nil

	default:
		return fmt.Errorf("admin password: unknown command %q", args[0])
	}
}

func adminList(ctx context.Context, registry *adminauth.Registry) error {
	all, err := registry.List(ctx)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Println("no console credentials")
		fmt.Println("  bykami -db … admin password add kasir-1")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "LABEL\tCREATED\tLAST USED\tSTATE\tMANAGER(via)\tSOURCE\tEMAIL\tPASSWORD")
	for _, c := range all {
		state := "ok"
		if c.Disabled {
			state = "disabled"
		}
		mgr := "no"
		if c.CanManage {
			mgr = "yes (console)"
		} else if c.ViaAbsensi {
			mgr = "yes (Absensi)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%t\n", c.Label, day(c.CreatedAt), dayPtr(c.LastUsedAt), state, mgr, c.Source, c.Email, c.PasswordEnabled)
	}
	return w.Flush()
}

func day(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format("2006-01-02 15:04")
}

func dayPtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "never"
	}
	return t.Format("2006-01-02 15:04")
}

func adminPreview(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT u.email,COALESCE(u.google_sub,'')<>'',COALESCE(c.label,'-'),c.disabled_at IS NOT NULL
 FROM attendance_users u LEFT JOIN admin_credentials c ON c.attendance_user_id=u.id
 WHERE u.status='ACTIVE' AND u.role='ADMIN' ORDER BY u.email`)
	if err != nil {
		return err
	}
	defer rows.Close()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "EMAIL\tGOOGLE BOUND\tLINKED OPERATOR\tDISABLED")
	for rows.Next() {
		var email, label string
		var bound, disabled bool
		if err = rows.Scan(&email, &bound, &label, &disabled); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s\t%t\t%s\t%t\n", email, bound, label, disabled)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return w.Flush()
}
