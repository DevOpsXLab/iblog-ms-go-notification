// Command migrate applies the notification service's migrations to DB_DSN.
package main

import (
	"os"

	"github.com/iBlog/iblog-ms-go-notification/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-notification/migrations"
)

func main() {
	if err := runx.Migrate(migrations.FS, os.Args[1:]); err != nil {
		runx.Fatal("notification migrate", err)
	}
}
