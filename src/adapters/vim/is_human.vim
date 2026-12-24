if !has('vim9script')
  finish
endif
vim9script
# Installed by is-human (https://github.com/stepanvanzuriak/is-human).
# Remove it with: is-human connect
#
# Notes for each changed line whether it was typed or inserted in one go, and
# leaves that for the is-human watcher on save. Does nothing in repositories
# without is-human. Everything stays inside the repository's .git directory.

const BIN = '@BIN@'
const MAX_LINES = 20000
const SLACK = 20         # characters a completion or auto-pair may add
const BURST_MS = 5.0     # keys closer together than this are not typed
const BURST_KEYS = 15
const MIN_KEY = 8        # shorter lines are too common to recognise again

var states: dict<dict<any>> = {}
var typed = 0
var pasted = false
var burst = 0
var last_key = reltime()
var counter = 0

def Squash(text: string): string
  return substitute(text, '\s\+', '', 'g')
enddef

# How many characters were entered to turn one text into the other.
def Entered(from: string, to: string): number
  var limit = min([len(from), len(to)])
  var lo = 0
  var hi = limit
  while lo < hi
    var mid = (lo + hi + 1) / 2
    if strpart(from, 0, mid) == strpart(to, 0, mid)
      lo = mid
    else
      hi = mid - 1
    endif
  endwhile
  var prefix = lo
  lo = 0
  hi = limit - prefix
  while lo < hi
    var mid = (lo + hi + 1) / 2
    if strpart(from, len(from) - mid) == strpart(to, len(to) - mid)
      lo = mid
    else
      hi = mid - 1
    endif
  endwhile
  return len(to) - prefix - lo
enddef

def Attach()
  var buf = string(bufnr())
  if has_key(states, buf)
    remove(states, buf)
  endif
  var file = expand('%:p')
  if &buftype != '' || file == '' || file =~ '^\a\+://' || line('$') > MAX_LINES
    return
  endif
  var out = systemlist(shellescape(BIN) .. ' editor-path ' .. shellescape(file) .. (has('win32') ? ' 2>NUL' : ' 2>/dev/null'))
  if v:shell_error != 0 || len(out) != 2
    return
  endif
  var lines = getline(1, '$')
  states[buf] = {
    state: out[0], path: out[1], file: file, tick: b:changedtick,
    lines: lines, marks: mapnew(lines, (_, _) => [0, 0]), gone: {},
  }
enddef

# Compares the buffer with the last look at it. Each line's mark counts the
# characters that were typed and the characters that were inserted.
def Track()
  var buf = string(bufnr())
  if !has_key(states, buf)
    typed = 0
    pasted = false
    return
  endif
  var st = states[buf]
  if st.tick == b:changedtick
    return
  endif
  st.tick = b:changedtick
  var now = getline(1, '$')
  var old: list<string> = st.lines
  var marks: list<any> = st.marks
  if len(now) > MAX_LINES
    remove(states, buf)
    return
  endif

  var limit = min([len(old), len(now)])
  var pre = 0
  while pre < limit && old[pre] == now[pre]
    ++pre
  endwhile
  var post = 0
  while post < limit - pre && old[len(old) - 1 - post] == now[len(now) - 1 - post]
    ++post
  endwhile
  var was = mapnew(slice(old, pre, len(old) - post), (_, l) => Squash(l))
  var is = mapnew(slice(now, pre, len(now) - post), (_, l) => Squash(l))
  var was_marks = slice(marks, pre, len(old) - post)

  for i in range(len(was))
    if len(was[i]) >= MIN_KEY
      st.gone[was[i]] = was_marks[i]
    endif
  endfor

  var same = len(was) == len(is)
  var each: list<number> = []
  var total = 0
  var size = 0
  if same
    for i in range(len(is))
      add(each, Entered(was[i], is[i]))
      total += each[i]
      size += len(is[i])
    endfor
  else
    total = Entered(join(was, ''), join(is, ''))
    each = mapnew(is, (_, l) => min([len(l), total]))
  endif

  var by_hand = !pasted && total <= typed + SLACK
  # A command such as :s that changes parts of lines is the person's doing.
  if !by_hand && !pasted && same && typed == 0 && mode() !~ '^[iR]' && total * 2 < size
    by_hand = true
  endif

  var new_marks: list<any> = []
  for i in range(len(is))
    if is[i] == ''
      add(new_marks, [0, 0])
      continue
    endif
    if has_key(st.gone, is[i]) # undone, or moved within the file
      add(new_marks, st.gone[is[i]])
      continue
    endif
    var base = same ? was_marks[i] : len(was) == 1 ? was_marks[0] : [0, 0]
    var n = max([each[i], 1])
    add(new_marks, by_hand ? [base[0] + n, base[1]] : [base[0], base[1] + n])
  endfor

  st.marks = slice(marks, 0, pre) + new_marks + slice(marks, len(old) - post)
  st.lines = now
  typed = 0
  pasted = false
enddef

def Key()
  if reltimefloat(reltime(last_key)) * 1000 < BURST_MS
    ++burst
  else
    burst = 0
  endif
  last_key = reltime()
  if burst >= BURST_KEYS
    pasted = true
  endif
  if v:char !~ '\s'
    typed += len(v:char)
  endif
enddef

def Saved()
  var buf = string(bufnr())
  if !has_key(states, buf)
    Attach() # is-human may have been installed since the file was opened
    return
  endif
  var st = states[buf]
  if expand('<afile>:p') != st.file
    return
  endif
  Track()
  var lines: dict<string> = {}
  for i in range(len(st.lines))
    var m = st.marks[i]
    if m[0] + m[1] > 0
      lines[st.lines[i]] = m[0] >= m[1] ? 'typed' : 'inserted'
    endif
  endfor
  if empty(lines)
    return
  endif
  ++counter
  var name = 'vim-' .. getpid() .. '-' .. counter
  var tmp = st.state .. '/tmp/' .. name
  writefile([json_encode({kind: 'editor', path: st.path, lines: lines})], tmp)
  rename(tmp, st.state .. '/req/' .. name)
enddef

# A problem here must never get in the way of editing.
def Safely(Func: func())
  try
    Func()
  catch
    var buf = string(bufnr())
    if has_key(states, buf)
      remove(states, buf)
    endif
  endtry
enddef

def Forget(buf: string)
  if has_key(states, buf)
    remove(states, buf)
  endif
enddef

augroup is_human
  autocmd!
  autocmd BufReadPost,BufNewFile,BufFilePost,FileChangedShellPost * Safely(Attach)
  autocmd BufUnload * Forget(expand('<abuf>'))
  autocmd InsertCharPre * Safely(Key)
  autocmd TextChanged,TextChangedI,TextChangedP,InsertLeave,BufWritePre * Safely(Track)
  autocmd BufWritePost * Safely(Saved)
augroup END
