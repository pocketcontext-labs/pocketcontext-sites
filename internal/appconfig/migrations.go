package appconfig

import (
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func init() {
	core.AppMigrations.Register(migrate1810400000Users, func(app core.App) error {
		return errors.New("Account policy rollback requires a deliberate backup restore.")
	}, "1810400000_users.js")

	core.AppMigrations.Register(migrate1810400200PublicPassword, func(app core.App) error {
		users, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			return err
		}
		users.Fields.RemoveByName("publicPasswordStrong")
		return app.Save(users)
	}, "1810400200_public_password.js")
}

func strPtr(s string) *string { return &s }

func migrate1810400000Users(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	users.ListRule = nil
	users.ViewRule = strPtr("id = @request.auth.id")
	users.CreateRule = nil
	users.UpdateRule = nil
	users.DeleteRule = nil
	users.ManageRule = nil
	users.AuthRule = strPtr("")
	users.PasswordAuth.Enabled = true
	users.PasswordAuth.IdentityFields = []string{"email"}
	users.OAuth2.Enabled = false
	users.OTP.Enabled = false
	users.MFA.Enabled = false
	users.AuthToken.Duration = 604800
	users.AuthAlert.Enabled = false
	return app.Save(users)
}

func migrate1810400200PublicPassword(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	users.Fields.Add(&core.BoolField{Name: "publicPasswordStrong", Hidden: true})
	return app.Save(users)
}
