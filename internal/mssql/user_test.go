// Copyright (c) 2024 muecahit94
// SPDX-License-Identifier: MIT

package mssql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	mssqldb "github.com/microsoft/go-mssqldb"
)

func TestUserPrincipalTypes(t *testing.T) {
	// G (Windows group) must be read like the other user types, otherwise a user created
	// for a group login cannot be found again.
	for _, typ := range []string{"'S'", "'U'", "'G'", "'E'", "'X'"} {
		if !strings.Contains(userPrincipalTypes, typ) {
			t.Errorf("userPrincipalTypes %q must contain %s", userPrincipalTypes, typ)
		}
	}
	// Roles and certificate users are not users in this sense.
	for _, typ := range []string{"'R'", "'C'", "'K'", "'A'"} {
		if strings.Contains(userPrincipalTypes, typ) {
			t.Errorf("userPrincipalTypes %q must not contain %s", userPrincipalTypes, typ)
		}
	}
}

func TestCreateUserStatement(t *testing.T) {
	tests := []struct {
		name                      string
		user, login, schema, want string
	}{
		{"for login", "app", "app_login", "dbo", "CREATE USER [app] FOR LOGIN [app_login] WITH DEFAULT_SCHEMA = [dbo]"},
		{"without login", "app", "", "dbo", "CREATE USER [app] WITHOUT LOGIN WITH DEFAULT_SCHEMA = [dbo]"},
		{"windows group", `DOMAIN\group`, `DOMAIN\group`, "dbo", `CREATE USER [DOMAIN\group] FOR LOGIN [DOMAIN\group] WITH DEFAULT_SCHEMA = [dbo]`},
		{"closing bracket is escaped", "a]b", "c]d", "s]t", "CREATE USER [a]]b] FOR LOGIN [c]]d] WITH DEFAULT_SCHEMA = [s]]t]"},
		{"injection attempt stays inside the identifier", "x]; DROP USER y; --", "", "dbo", "CREATE USER [x]]; DROP USER y; --] WITHOUT LOGIN WITH DEFAULT_SCHEMA = [dbo]"},
	}
	for _, tt := range tests {
		if got := createUserStatement(tt.user, tt.login, tt.schema); got != tt.want {
			t.Errorf("%s: createUserStatement() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestAlterUserLoginStatement(t *testing.T) {
	tests := []struct{ user, login, want string }{
		{"app", "app_login", "ALTER USER [app] WITH LOGIN = [app_login]"},
		{`DOMAIN\u`, `DOMAIN\u`, `ALTER USER [DOMAIN\u] WITH LOGIN = [DOMAIN\u]`},
		{"a]b", "c]d", "ALTER USER [a]]b] WITH LOGIN = [c]]d]"},
		{"x", "y]; DROP USER z; --", "ALTER USER [x] WITH LOGIN = [y]]; DROP USER z; --]"},
	}
	for _, tt := range tests {
		if got := alterUserLoginStatement(tt.user, tt.login); got != tt.want {
			t.Errorf("alterUserLoginStatement(%q, %q) = %q, want %q", tt.user, tt.login, got, tt.want)
		}
	}
}

func TestAzureADUserStatement(t *testing.T) {
	const objectID = "cbb9c7db-2777-47b7-8954-0269ae3dc553"
	const sid = "0xDBC7B9CB7727B74789540269AE3DC553"
	tests := []struct {
		name, user, objectID, principalType, want string
	}{
		{"object ID defaults to a user", "app-identity", objectID, "",
			"CREATE USER [app-identity] WITH SID = " + sid + ", TYPE = E, DEFAULT_SCHEMA = [dbo]"},
		{"object ID of a user", "app-identity", objectID, AzureADUserType,
			"CREATE USER [app-identity] WITH SID = " + sid + ", TYPE = E, DEFAULT_SCHEMA = [dbo]"},
		{"object ID of a group", "GRP_APPLICATIONS", objectID, AzureADGroupType,
			"CREATE USER [GRP_APPLICATIONS] WITH SID = " + sid + ", TYPE = X, DEFAULT_SCHEMA = [dbo]"},
		{"no object ID ignores the type", "alice@contoso.com", "", AzureADGroupType,
			"CREATE USER [alice@contoso.com] FROM EXTERNAL PROVIDER WITH DEFAULT_SCHEMA = [dbo]"},
		{"name is quoted", "a]b", objectID, AzureADGroupType,
			"CREATE USER [a]]b] WITH SID = " + sid + ", TYPE = X, DEFAULT_SCHEMA = [dbo]"},
	}
	for _, tt := range tests {
		got, err := azureADUserStatement(tt.user, tt.objectID, tt.principalType, "dbo")
		if err != nil {
			t.Errorf("%s: azureADUserStatement() error = %v", tt.name, err)
			continue
		}
		if got != tt.want {
			t.Errorf("%s: azureADUserStatement() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestAzureADUserStatementRejectsInvalidInput(t *testing.T) {
	tests := []struct{ name, objectID, principalType string }{
		{"unknown type", "cbb9c7db-2777-47b7-8954-0269ae3dc553", "S"},
		{"injected type", "cbb9c7db-2777-47b7-8954-0269ae3dc553", "X; DROP USER [dbo]"},
		{"invalid object ID", "not-a-guid", AzureADGroupType},
	}
	for _, tt := range tests {
		if got, err := azureADUserStatement("user", tt.objectID, tt.principalType, "dbo"); err == nil {
			t.Errorf("%s: azureADUserStatement() = %q, want an error", tt.name, got)
		}
	}
}

type stubQueryFunc func(query string, args []driver.NamedValue) (driver.Rows, error)

type stubConnector struct {
	query stubQueryFunc
}

func (c stubConnector) Connect(context.Context) (driver.Conn, error) {
	return stubConn(c), nil
}

func (c stubConnector) Driver() driver.Driver { return nil }

type stubConn struct {
	query stubQueryFunc
}

func (c stubConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not implemented") }
func (c stubConn) Close() error                        { return nil }
func (c stubConn) Begin() (driver.Tx, error)           { return nil, errors.New("not implemented") }
func (c stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(query, args)
}

type stubRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestNeedsLoginLookup(t *testing.T) {
	sid := []byte{1, 2, 3, 4}
	tests := []struct {
		name string
		user *User
		want bool
	}{
		{"nil user", nil, false},
		{"already has login name", &User{AuthenticationType: AuthenticationTypeInstance, LoginName: "app_login", sid: sid}, false},
		{"empty sid", &User{AuthenticationType: AuthenticationTypeInstance}, false},
		{"entra id external user", &User{Type: AzureADUserType, AuthenticationType: AuthenticationTypeExternal, sid: sid}, false},
		{"entra id external group", &User{Type: AzureADGroupType, AuthenticationType: AuthenticationTypeExternal, sid: sid}, false},
		{"without login user", &User{Type: "S", AuthenticationType: AuthenticationTypeNone, sid: sid}, false},
		{"windows user", &User{Type: "U", AuthenticationType: "WINDOWS", sid: sid}, false},
		{"sql instance user missing login name", &User{Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid}, true},
	}
	for _, tt := range tests {
		if got := needsLoginLookup(tt.user); got != tt.want {
			t.Errorf("%s: needsLoginLookup() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestFillLoginNameSkipsNonInstanceUsers(t *testing.T) {
	sid := []byte{1, 2, 3, 4}
	for _, authType := range []string{AuthenticationTypeExternal, AuthenticationTypeNone, "WINDOWS", ""} {
		t.Run("auth_"+authType, func(t *testing.T) {
			queries := 0
			db := sql.OpenDB(stubConnector{query: func(string, []driver.NamedValue) (driver.Rows, error) {
				queries++
				return nil, mssqldb.Error{Number: sqlErrPermissionDenied, Message: "SELECT permission was denied on sys.sql_logins"}
			}})
			defer db.Close()

			c := &Client{db: db}
			user := &User{Name: "sg-example", Type: AzureADGroupType, AuthenticationType: authType, sid: sid}
			if err := c.fillLoginName(context.Background(), user); err != nil {
				t.Fatalf("fillLoginName() unexpected error: %v", err)
			}
			if queries != 0 {
				t.Errorf("expected 0 queries to sys.sql_logins for AuthenticationType=%q, got %d", authType, queries)
			}
		})
	}
}

func TestFillLoginNameInstanceUser(t *testing.T) {
	sid := []byte{1, 2, 3, 4}

	t.Run("resolves login name", func(t *testing.T) {
		db := sql.OpenDB(stubConnector{query: func(query string, _ []driver.NamedValue) (driver.Rows, error) {
			if !strings.Contains(query, "sys.sql_logins") {
				t.Fatalf("unexpected query: %s", query)
			}
			return &stubRows{cols: []string{"name"}, data: [][]driver.Value{{"app_login"}}}, nil
		}})
		defer db.Close()

		c := &Client{db: db}
		user := &User{Name: "app_user", Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid}
		if err := c.fillLoginName(context.Background(), user); err != nil {
			t.Fatalf("fillLoginName() unexpected error: %v", err)
		}
		if user.LoginName != "app_login" {
			t.Errorf("user.LoginName = %q, want %q", user.LoginName, "app_login")
		}
	})

	t.Run("orphaned instance user returns nil", func(t *testing.T) {
		db := sql.OpenDB(stubConnector{query: func(string, []driver.NamedValue) (driver.Rows, error) {
			return &stubRows{cols: []string{"name"}}, nil
		}})
		defer db.Close()

		c := &Client{db: db}
		user := &User{Name: "orphaned_user", Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid}
		if err := c.fillLoginName(context.Background(), user); err != nil {
			t.Fatalf("fillLoginName() unexpected error: %v", err)
		}
		if user.LoginName != "" {
			t.Errorf("user.LoginName = %q, want empty", user.LoginName)
		}
	})

	t.Run("returns permission denied for GetUser", func(t *testing.T) {
		db := sql.OpenDB(stubConnector{query: func(string, []driver.NamedValue) (driver.Rows, error) {
			return nil, mssqldb.Error{Number: sqlErrPermissionDenied, Message: "The SELECT permission was denied on the object 'sql_logins', database 'master', schema 'sys'."}
		}})
		defer db.Close()

		c := &Client{db: db}
		user := &User{Name: "app_user", Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid}
		err := c.fillLoginName(context.Background(), user)
		if err == nil || !isPermissionDenied(err) {
			t.Fatalf("fillLoginName() err = %v, want permission denied", err)
		}
	})
}

func TestFillListLoginNames(t *testing.T) {
	sid := []byte{1, 2, 3, 4}

	t.Run("ignores permission denied on sql_logins when listing users", func(t *testing.T) {
		db := sql.OpenDB(stubConnector{query: func(string, []driver.NamedValue) (driver.Rows, error) {
			return nil, mssqldb.Error{Number: sqlErrPermissionDenied, Message: "SELECT permission was denied"}
		}})
		defer db.Close()

		c := &Client{db: db}
		users := []User{
			{Name: "dbo", Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid},
			{Name: "sg-example", Type: AzureADGroupType, AuthenticationType: AuthenticationTypeExternal, sid: sid},
		}
		if err := c.fillListLoginNames(context.Background(), users); err != nil {
			t.Fatalf("fillListLoginNames() unexpected error: %v", err)
		}
	})

	t.Run("propagates non-permission errors", func(t *testing.T) {
		db := sql.OpenDB(stubConnector{query: func(string, []driver.NamedValue) (driver.Rows, error) {
			return nil, mssqldb.Error{Number: 1205, Message: "deadlock"}
		}})
		defer db.Close()

		c := &Client{db: db}
		users := []User{
			{Name: "dbo", Type: "S", AuthenticationType: AuthenticationTypeInstance, sid: sid},
		}
		if err := c.fillListLoginNames(context.Background(), users); err == nil {
			t.Fatal("fillListLoginNames() expected error, got nil")
		}
	})
}
