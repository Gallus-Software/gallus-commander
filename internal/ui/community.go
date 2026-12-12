package ui

import "github.com/rivo/tview"

// CommunityURL is the invitation to the Discord server of all Gallus programs
// (forum "gallus-commander"). The program never opens it by itself and never
// contacts it; the address is only shown, so that the user can open it in a
// browser. This is the only place that holds the address.
const CommunityURL = "https://discord.gg/HbPzfcP6Xh"

// showCommunity tells where to ask questions, report errors and share ideas.
func (a *App) showCommunity() {
	t := a.tr.T
	a.showWideMessage("about", t("community.title"), t("community.text", CommunityURL))
}

// showWideMessage is showMessage with a fixed width, so that an address does
// not break across lines and can still be marked and copied in the terminal.
func (a *App) showWideMessage(name, title, text string) {
	const width = 66
	view := tview.NewTextView().SetTextAlign(tview.AlignCenter).SetText(text)
	lines := len(tview.WordWrap(text, width-4))
	if lines < 1 {
		lines = 1
	}
	closeDialog := func() { a.closeModal(name) }
	buttons := tview.NewForm().SetButtonsAlign(tview.AlignCenter)
	buttons.AddButton(a.tr.T("button.ok"), closeDialog)
	buttons.SetCancelFunc(closeDialog)
	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(view, lines+1, 0, false).
		AddItem(buttons, 3, 0, true)
	box.SetBorder(true).SetTitle(" " + title + " ")
	a.showModal(name, centered(box, width, lines+1+3+2), buttons)
	a.modals[len(a.modals)-1].bounds = box
}
