# A telemetry sample names the namespace its key is read in
#
# Every catalog key has a namespace: builtin for the platform's, local for the operator's (#318). A
# pushed item may now name one (#1433). Omitted, the name walks the search path, local then builtin.
# Named, the name is read in that namespace only: builtin reaches the platform's row even where an
# operator's row of the same name would shadow it, and a namespace holding no such row rejects the
# item, saying which namespace it searched.

Type "# A panel of this demo's own to push for"
Enter
Wait
Type `omniglass component create --name ns-demo-panel --product generic-device --location regional-01.regional-01-main | jq -c '{name}'`
Enter
Wait
Type `c='regional-01.regional-01-main.$comp.ns-demo-panel'`
Enter
Wait

Type "# audio-level is the platform's (official), so it lives in builtin"
Enter
Wait
Type `omniglass metric-type get audio-level | jq -c '{name, official}'`
Enter
Wait

Type "# One push, four items: bare, named builtin, and named in two namespaces that hold no audio-level"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$c\"}" --metrics '[{"name":"audio-level","value":-21},{"namespace":"builtin","name":"audio-level","value":-22},{"namespace":"local","name":"audio-level","value":-23},{"namespace":"acme","name":"audio-level","value":-24}]' | jq -c '{accepted: .accepted.metrics, rejected}'`
Enter
Wait
Hide
Type `demo_until 30 'omniglass component metric sample list "$c" audio-level | jq -e "[.samples[]] | length == 2"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show

Type "# Both accepted samples landed on builtin's audio-level; local and acme hold none, so nothing fell back"
Enter
Wait
Type `omniglass component metric sample list "$c" audio-level | jq -c '[.samples[].value] | sort'`
Enter
Wait

Type "# The platform's namespace was og until it was renamed builtin: a push still naming og is refused, never mapped"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$c\"}" --metrics '[{"namespace":"og","name":"audio-level","value":-25}]' | jq -c '.rejected'`
Enter
Wait
