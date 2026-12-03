# One removal vocabulary: DELETE soft or hard, :undelete and :purge
#
# Every route that removes says which kind it is, generated from where it is registered: a DELETE
# is soft when the row is kept and hard when it is not, :undelete brings a soft-deleted resource
# back, and :purge removes it permanently. A user's archive is now its soft DELETE, its restore is
# :undelete, and the released :archive and :restore stay as deprecated aliases (#2916, ADR-2916).

Hide
Type `demo_hush 'omniglass user create --username dana'`
Enter
Wait
Type "clear"
Enter
Wait
Show

Type "# The help says what each removal keeps, generated from the route"
Enter
Wait
Type `omniglass user delete --help | grep -o 'Soft delete: [^.]*'`
Enter
Wait
Type `omniglass tag delete --help | grep -o 'Hard delete: [^.]*'`
Enter
Wait
Type "# DELETE archives dana: hidden from the directory, kept, inactive"
Enter
Wait
Type `omniglass user delete dana && omniglass user list | jq -c '[.users[].person.username] | index("dana")'`
Enter
Wait
Type `omniglass user get dana | jq -c '{username: .person.username, active, archived: (.archived_at != null)}'`
Enter
Wait
Type "# :undelete brings her back"
Enter
Wait
Type `omniglass user undelete dana && omniglass user get dana | jq -c '{username: .person.username, active, archived: (.archived_at != null)}'`
Enter
Wait
Type "# The released :archive still works, marked deprecated"
Enter
Wait
Type `omniglass user archive --help | grep -o 'Deprecated: use [^,]*'`
Enter
Wait
Type "# :purge removes a soft-deleted user permanently"
Enter
Wait
Type `omniglass user delete dana && omniglass user purge dana && (omniglass user get dana 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true)`
Enter
Wait
