# Opening Tunvi invites on Windows

Launch `Tunvi.exe` once as your normal desktop user to enable `tunvi:` links.
This applies both to a portable copy and to the app installed with the signed
preview package. The association belongs only to your account and does not
require elevation, even when you installed the optional VPN service with an
administrator account.

If you move or replace a portable copy, close any running Tunvi tray instance
and launch the desired executable to update the association. If you remove
Tunvi and want to remove its association too, delete the
`HKEY_CURRENT_USER\Software\Classes\tunvi` key from your own account.
