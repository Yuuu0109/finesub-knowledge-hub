package main

import (
	"context"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// ShowEditMenu leaves editing and clipboard access to the native menu roles.
// The page only sends the kind of field and whether it has a selection.
func (shellService) ShowEditMenu(ctx context.Context, kind string, selected bool, x, y int) {
	win := mygo.CallerWindow(ctx)
	if win == nil {
		return
	}
	canPaste := (kind == "text" || kind == "password") && slices.Contains(mygo.Clipboard.Formats(), transfer.Text)
	if items := editMenuItems(kind, selected, canPaste); len(items) > 0 {
		mygo.NewMenu(items).PopupAt(win, x, y)
	}
}

func editMenuItems(kind string, selected, canPaste bool) []*mygo.MenuItem {
	var items []*mygo.MenuItem
	switch kind {
	case "selection":
		return []*mygo.MenuItem{{Role: mygo.RoleCopy}}
	case "text":
		items = []*mygo.MenuItem{
			{Role: mygo.RoleCut, Disabled: !selected},
			{Role: mygo.RoleCopy, Disabled: !selected},
		}
	case "password":
		// Never offer to cut or copy a secret.
	default:
		return nil
	}
	return append(items,
		&mygo.MenuItem{Role: mygo.RolePaste, Disabled: !canPaste},
		&mygo.MenuItem{Role: mygo.RoleSelectAll},
	)
}
