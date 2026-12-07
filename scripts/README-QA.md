# Core-X REV28 QA for Windows x64

Extract all files and run START-CORE-X-QA.cmd. Open http://127.0.0.1:8585
on the same computer and create an administrator from the local setup page.
Stop any instance already using that port before starting QA.

The QA launcher uses its own data directory under
`%LOCALAPPDATA%\JMS\CoreX-REV28-QA`. It listens only on loopback and
disables announcement discovery. Use disposable data and test devices.
This edition does not enforce a license and is not the customer distribution.
