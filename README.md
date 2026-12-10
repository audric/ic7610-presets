# IC-7610 presets over the LAN

Memorizes sets of Icom IC-7610 settings and puts them back with one click or
one command, like the preset feature of the IC-7300. Both versions log into
the radio's built-in network server directly; no other software is needed.

| Folder        | What it is                                                        |
|---------------|-------------------------------------------------------------------|
| `go/`         | One program with a graphical control panel shown in the web browser |
| `powershell/` | A command-line script, with double-click `.bat` launchers for Windows |

![The control panel: frequency display, one key per preset, and the radio's settings](go/screenshot.png)

Presets included in both folders:

| Preset    | Mode          | Transmit audio from | Compressor / NB |
|-----------|---------------|---------------------|-----------------|
| `phone`   | LSB, DATA off | MIC                 | ON / ON         |
| `ft8_lan` | USB-D1        | LAN                 | OFF / OFF       |
| `ft8_usb` | USB-D1        | USB                 | OFF / OFF       |

Each version keeps its presets (`<name>.json`) and its login file
(`ic7610.config.json`) in its own folder. The file formats are the same, so
presets can be copied from one folder to the other.

## Requirements

- On the radio: SET > Network, Network Control ON, with a network user and password.
- No other program (wfview, RS-BA1, ...) connected to the radio's network
  server at the moment a preset is read or applied. Each action logs in, does
  its work and logs out again.
  The radio serves one network session at a time: tested with another program
  connected, it refused to open a second control stream and left the first
  one connected (`go/ic7610 -read -force` repeats that test).

## Graphical version (`go/`)

Build both programs (needs Go 1.24 or newer):

    go/build.sh

This makes `go/ic7610` for Linux and `go/ic7610.exe` for Windows. For Windows,
copy `ic7610.exe` and the preset `.json` files into one folder and double-click
the exe. On Linux run `go/ic7610`.

The program opens its panel at http://127.0.0.1:7610/ in the default browser.
The panel shows the radio's frequency, mode and transmit audio source, one
large key per preset (the one matching the radio is lit), and the full list of
settings. From the panel you can apply a preset, optionally with its frequency,
save the radio's current settings as a preset, and change the login.

The program only listens on this computer, and ends by itself a few seconds
after the panel's browser tab is closed. On first run it asks for the radio's
IP address, user name and password.

## Command-line version (`powershell/`)

Needs Windows PowerShell 5.1 (built into Windows) or PowerShell 7 (Windows or Linux).

Windows: in the `powershell` folder, double-click `PHONE.bat`, `FT8_LAN.bat`,
`FT8_USB.bat` or `STATUS.bat`.

Any system:

    pwsh -NoProfile -File powershell/ic7610.ps1 status
    pwsh -NoProfile -File powershell/ic7610.ps1 load phone
    pwsh -NoProfile -File powershell/ic7610.ps1 load ft8_lan -Freq
    pwsh -NoProfile -File powershell/ic7610.ps1 save ft8_usb

(On Windows PowerShell 5.1 use `powershell -ExecutionPolicy Bypass` in place of `pwsh`.)

- `status` shows the radio's current settings.
- `save <name>` reads the settings from the radio into `<name>.json`.
- `load <name>` writes them back and reads each one back to confirm.
  The frequency is only restored with `-Freq`.

On first run the script asks for the radio's IP address, user name and password.

## Login file

`ic7610.config.json` holds the password in plain text and is ignored by git.
`ic7610.config.example.json` shows the format.

## Settings stored in a preset

Mode with DATA on/off and filter, frequency, filter width, RF power, mic gain,
speech compressor and its level, AGC, noise blanker, noise reduction, MOD input
for DATA off and for DATA1, LAN MOD level, USB MOD level.

The MOD input and MOD level settings are SET-menu items addressed by number
(CI-V `1A 05 00 89` to `00 92`). They are only written when `writeMenuItems`
is true in the login file. On another firmware or model, read the radio first
and compare those lines with the radio's screen before enabling it.

Neither version ever keys the transmitter.

## Protocol and credit

The network login and packet layout follow the wfview project's source
(https://wfview.org). Thanks to its authors for documenting Icom's protocol.

## License

Copyright (C) 2026 Audric IW1GEU

GPL-3.0-or-later. See `LICENSE`.

This program is distributed in the hope that it will be useful, but WITHOUT
ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS
FOR A PARTICULAR PURPOSE.
