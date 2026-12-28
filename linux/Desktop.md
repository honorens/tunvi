# Tunvi for Linux

Extract the archive to the directory where you want to keep it, then run
`./tunvi-app` as your normal desktop user. The app associates `tunvi:` invite
links with that executable in your XDG desktop profile. If you move the
directory, launch Tunvi from the new location once. If your desktop already
has a different handler, change the default in its applications settings.
For system packages, install `app.tunvi.desktop` in the desktop applications
directory, `tunvi-app` on `PATH`, and `tunvi.png` as the `tunvi` icon.

Install `xdg-utils` for default application registration and Zenity (or a
compatible dialog backend available to Zenity) for the import and save
dialogs. Listening and playing require the ALSA runtime (`libasound.so.2`)
and an accessible default PCM device. If you use PulseAudio or PipeWire,
install your distribution's corresponding ALSA plugin.
