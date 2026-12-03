# The component list pages by default
#
# GET /components used to answer with every component the caller may read. It
# now answers one page, at most 1000 rows, with a next_page_token to pass back
# as page_token for the rest and total counting every match, so a fleet of
# thousands is read a page at a time (#2942). Here a page of two, the total
# beside it, and the next page continuing with no row repeated.

Type "# The first page of two, and how many components there are in all"
Enter
Wait
Type `omniglass component list --limit 2 | jq -c '{shown: (.components | length), more_than_shown: (.total > 2), has_next: (.next_page_token != null)}'`
Enter
Wait

Type "# The next page starts where that one stopped: no component appears on both"
Enter
Wait
Type `first=$(omniglass component list --limit 2)`
Enter
Wait
Type `next=$(echo "$first" | jq -r .next_page_token)`
Enter
Wait
Type `second=$(omniglass component list --limit 2 --page-token "$next")`
Enter
Wait
Type `jq -n --argjson a "$first" --argjson b "$second" '[$a.components[].path, $b.components[].path] | length == (unique | length)'`
Enter
Wait

Type "# With no limit the page is the default 1000, never the whole fleet"
Enter
Wait
Type `omniglass component list | jq -c '{rows_at_most_1000: (.components | length <= 1000)}'`
Enter
Wait
