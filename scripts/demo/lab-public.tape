# A public lab: visitors sign in as a read-only guest, and the owner's login is locked out
#
# omniglass lab run --public (#3226) turns guest sign-in on: POST /auth/guest, with no username or
# password, starts a session of its own for the platform guest, which holds the guest role, every
# read a viewer has and no write of any kind. Every person, the owner dev included, gets a random
# password nobody is shown, so dev / dev no longer signs in. The guest reads the fleet like a
# viewer; a write, here acknowledging an alarm or changing its own profile, is refused with a 403.

# demo-needs: docker-socket

Hide
Type `demo_hush 'omniglass lab run --scenario university --public --port 0 --ready-file /tmp/pub.env >/tmp/pub.log 2>&1 & pub=$!'`
Enter
Wait
Type `demo_until 280 'test -s /tmp/pub.env' || demo_hush 'tail -30 /tmp/pub.log'`
Enter
Wait@290s
Type `demo_hush '. /tmp/pub.env; export OMNIGLASS_SERVER=$LAB_HOST_URL'`
Enter
Wait
Type `demo_until 200 'OMNIGLASS_TOKEN=$LAB_TOKEN omniglass component alarm list main-lecture-hall-1-projection-1 | jq -e ".alarms | length > 0"'`
Enter
Wait@210s
Type "clear"
Enter
Wait
Show

Type "# omniglass lab run --public: guest sign-in is the lab's only way in"
Enter
Wait
Type `grep -E 'sign in|Sign in|public lab' /tmp/pub.log`
Enter
Wait
Type "# The owner's well-known dev / dev no longer signs in"
Enter
Wait
Type `omniglass auth login --username dev --password dev 2>&1 | sed -n '/^{/,/^}/p' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# Guest sign-in needs no password: each sign-in is a session of its own"
Enter
Wait
Type `guest=$(omniglass auth guest | jq -r .token) && test -n "$guest" && echo "signed in as the guest, no password"`
Enter
Wait
Type "# The guest reads the fleet as a viewer would"
Enter
Wait
Type `OMNIGLASS_TOKEN=$guest omniglass auth me | jq -c '{user: .person.username, roles: [.grants[].role], permissions}'`
Enter
Wait
Type `OMNIGLASS_TOKEN=$guest omniglass system list | jq -c '[.systems[].name][:4]'`
Enter
Wait
Type "# A write is refused: acknowledging the lecture hall projector's alarm"
Enter
Wait
Type `alarm=$(OMNIGLASS_TOKEN=$guest omniglass component alarm list main-lecture-hall-1-projection-1 | jq -r '.alarms[0].id')`
Enter
Wait
Type `OMNIGLASS_TOKEN=$guest omniglass component alarm acknowledge main-lecture-hall-1-projection-1 $alarm 2>&1 | sed -n '/^{/,/^}/p' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# And so is changing the shared guest's own profile"
Enter
Wait
Type `OMNIGLASS_TOKEN=$guest omniglass auth update-profile --label Mallory 2>&1 | sed -n '/^{/,/^}/p' | jq -c '{status, detail}' || true`
Enter
Wait

Hide
Type `demo_hush 'kill -INT "$pub"; wait "$pub"'`
Enter
Wait@90s
Show
