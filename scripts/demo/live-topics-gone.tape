# A topic that stops resolving leaves the other topics live
#
# A page that follows a system which is then deleted used to have the console's whole live stream
# refused at its next reconnect, so every other topic fell back to a slow refresh (#2734). Now the
# stream drops the topic that does not resolve and names it in one gone event, and keeps the rest
# live. Here a watch follows the Hubble room's touch panel and a system that does not exist: the
# stream opens, says the missing topic is gone, and still names the touch panel when an alarm is
# raised on it. A topic out of the caller's scope reads exactly the same, so nothing leaks.

Hide
Type "clear"
Enter
Wait
Show

# The CLI prints a stream only when it ends, so the visible watch cannot be read while it runs. A
# hidden probe follows the same two topics over a plain socket (the recorder has no curl) into its
# own file: its `gone` and its `changed` say when the stream has done each (the alarm waits for the
# first, the read for the second). The visible watch outlasts the holds and typing the recorder
# puts between its start and the alarm (measured at about 19 s, #1247) more than twice over.
Type "# Follow the touch panel and a system that is not there, in the background"
Enter
Wait
Type `omniglass view watch --topics component:hq-mr86-1-touch-control-1,system:no-such-system --duration-seconds 45 > watch.txt &`
Enter
Wait
Hide
Type `demo_hush 'h=${OMNIGLASS_SERVER#http://}; exec 3<>/dev/tcp/${h%%:*}/${h##*:}; printf "GET /api/v1/views:watch?topics=component:hq-mr86-1-touch-control-1,system:no-such-system&duration_seconds=20 HTTP/1.0\r\nAuthorization: Bearer %s\r\n\r\n" "$OMNIGLASS_TOKEN" >&3; cat <&3 > probe.txt &'`
Enter
Wait
Type `demo_until 20 'grep -q "^event: gone" probe.txt'`
Enter
Wait
Show
Type "# Its touch surface drops out: an alarm, which recomputes its health"
Enter
Wait
Type `omniglass component alarm create hq-mr86-1-touch-control-1 --severity high --message 'touch unresponsive' --dedup-key touch | jq -c '{severity, message}'`
Enter
Wait
Hide
Type `demo_until 20 'grep -q "^event: changed" probe.txt'`
Enter
Wait
Type `demo_hush 'wait'`
Enter
Wait
Show
Type "# The stream named the missing topic once, and kept the panel's topic live"
Enter
Wait
Type `grep -A1 '^event: gone' watch.txt | sed -n 's/^data: //p' | jq -c .`
Enter
Wait
Type `grep -A1 '^event: changed' watch.txt | sed -n 's/^data: //p' | jq -c '{topic, op}'`
Enter
Wait
