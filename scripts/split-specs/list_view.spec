# The split of server/cmd/plmail/list_view.go, recorded so it can be re-run and
# re-proved. See scripts/split-file.sh for the format.
#
#   git show <commit-before-the-split>:server/cmd/plmail/list_view.go > /tmp/list_view.go
#   scripts/split-file.sh /tmp/list_view.go scripts/split-specs/list_view.spec --check
#   scripts/prove-split.sh --original /tmp/list_view.go --spec scripts/split-specs/list_view.spec
#
# The five segments tile the file in order, one concern each: the route that
# answers the list, the row shaping it does, the JMAP reads behind both views,
# the thread route, and the body it renders. The two file-level comment blocks
# (line:16, line:455) are anchored by line because a blank line below them
# keeps them off the declaration that follows.

target server/cmd/plmail

out list_view.go
from line:16
to runList
imports context net/http sort strconv strings

out list_rows.go
from membershipOf
to labelsOf
imports sort strconv

out list_jmap.go
from runMailboxGet
to runEmailGet
imports encoding/json strings

out thread_view.go
from line:455
to runThread
imports context encoding/json net/http sort strconv strings
imports github.com/muava12/pl_mail/server/internal/store

out thread_body.go
from readableBody
to threadAttachments
imports html strconv strings
imports github.com/muava12/pl_mail/server/internal/render
imports github.com/muava12/pl_mail/server/internal/store
