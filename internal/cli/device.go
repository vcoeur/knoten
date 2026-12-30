package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
)

func (p *program) deviceCommand() *cobra.Command {
	return p.groupCommand("device", "Your own devices that may sync with the server", p.deviceAddCommand(), p.deviceListCommand(), p.deviceRemoveCommand())
}

func (p *program) deviceAddCommand() *cobra.Command {
	var address string
	command := forOwner(p.notesCommand("add", "Make a code with which one of your devices can be paired, and show it this one time",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			code, expires, err := v.entrance().ReplacePairingCode(ctx, v.viewer, address)
			if errors.Is(err, access.ErrBadAddress) {
				return result{}, usageError("--public-url: %w", err)
			}
			if err != nil {
				return result{}, err
			}
			text := fmt.Sprintf("Pairing code for the server at %s:\n  %s\nIt works once and for %d minutes, until %s. Starting the server again, changing or removing the password, or ending every login also ends it. A code from before no longer works. "+
				"Whoever has it can read all your notes, so do not send it to anyone\n",
				code.Address, code, access.PairingCodeLifetime/time.Minute, localTime(expires))
			if strings.HasPrefix(code.Address, "http://") {
				text += "Only this computer can reach that address. For another one, give the address of the server with --public-url\n"
			}
			return result{data: exchange.PairingCode{Code: code.String(), Expires: exchange.Moment(expires)}, text: text}, nil
		}))
	command.Flags().StringVar(&address, "public-url", "http://"+server.UsualAddress, "the `URL` at which the device reaches the server, as for `knoten serve`")
	return command
}

func (p *program) deviceListCommand() *cobra.Command {
	return forOwner(p.notesCommand("list", "List the paired devices, also removed ones", func(ctx context.Context, v *vault, _ []string) (result, error) {
		devices, err := v.entrance().Devices(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		for _, device := range devices {
			fmt.Fprintf(&text, "%-20s  %s  %s\n", device.Name, device.ID, deviceState(device))
		}
		if len(devices) == 0 {
			text.WriteString("There is no device.\n")
		}
		return result{data: exchange.ListOf(devices, exchange.NewDevice), text: text.String()}, nil
	}))
}

func deviceState(device access.Device) string {
	state := "paired " + localTime(device.Created)
	if !device.Removed.IsZero() {
		state = "REMOVED " + localTime(device.Removed)
	}
	if device.LastUsed.IsZero() {
		return state + ", never used"
	}
	return state + ", last used in the hour from " + localTime(device.LastUsed)
}

func (p *program) deviceRemoveCommand() *cobra.Command {
	return forOwner(p.notesCommand("remove NAME-OR-ID", "End the access of a device for good. The notes that are on it stay there. If the text is the id of one device and the name of another, the id counts",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			devices, err := v.entrance().Devices(ctx, v.viewer)
			if err != nil {
				return result{}, err
			}
			wanted := arguments[0]
			// The id comes first, so that it always means the same device, whatever name another one was given.
			position := slices.IndexFunc(devices, func(device access.Device) bool { return device.ID == wanted })
			if position < 0 {
				position = slices.IndexFunc(devices, func(device access.Device) bool { return device.Name == wanted && device.Removed.IsZero() })
			}
			if position < 0 {
				return result{}, fmt.Errorf("a paired device with the name or the id %q: %w", wanted, notes.ErrNotFound)
			}
			removed, err := v.entrance().RemoveDevice(ctx, v.viewer, devices[position].ID)
			if err != nil {
				return result{}, err
			}
			return result{data: exchange.NewDevice(removed), text: fmt.Sprintf("The device %q with the id %s is removed, and can no longer reach the server. "+
				"The notes that are on it stay there\n", removed.Name, removed.ID)}, nil
		}))
}
