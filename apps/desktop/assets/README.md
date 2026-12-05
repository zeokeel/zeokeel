# Shell brand assets

`zeokeel-favicon.svg` is a verbatim copy of `logo/logo.svg` at the repository
root. The brand overlay (HANDOFF D15) serves it from the shell document server
as `/zeokeel-favicon.svg`; the DSH frontend package keeps its own favicon files
untouched.

`zeokeel-file-drop.js` is the page half of native file drops. The shell emits
the Wails application event `zeokeel:file-drop` with the validated paths; the
DSH frontend package cannot listen for a Wails event, so the overlay injects
this external classic script into the index head (`<script src=...>`, no inline
code) and it re-dispatches the drop as a DOM CustomEvent of the same name on
`window`. The document and the script are embedded together, so the shipped pair
cannot drift apart. Asserted by `filedrop_page_test.go`, which executes this
file in Node against a DOM harness.
