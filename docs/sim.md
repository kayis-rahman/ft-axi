# Simulator lease

`bin/fm-sim` (also `ft-axi sim`) keeps at most one iOS simulator booted on the Mac, whatever the device, and stops one run's shutdown from ending another's tests.

## Running a command

Run anything that uses any simulator, a temporary iPad included, as:

```sh
bin/fm-sim run --device <name or udid> -- <command>
```

The device defaults to the iPhone 18 Pro. `fm-sim run` waits in line while any other run holds the lease; the line serves the run that has waited longest, and a run started with `--urgent` goes before every run that is not urgent. While a run holds the lease, it shuts down other booted iOS simulators that no run holds or tests on, runs the command, and shuts its own simulator down afterwards if the run booted it. Use one device per run and never nest runs for two devices.

For a heavy run, give its ask to `fm-sim run` or `fm-sim temp` instead of putting `infinitary-load-axi run` around them:

```sh
bin/fm-sim run --processors <n> --memory-mib <MiB> -- <command>
```

The run then waits outside the heavy-run line until the simulator is free: no run holds or waits for the lease, and no `xcodebuild` is testing on the device or another booted iOS simulator. Only then does it join the line, and it takes the lease once the line starts it. So it holds no memory while it waits for the simulator, and no lease while it waits in the line. One such run is in the line at a time. The others wait their turn, urgent first, then longest waiting. An urgent run does not pass the one already in the line.

The older form, `infinitary-load-axi run ... -- bin/fm-sim run -- <command>`, still works, but joins the line at once and holds its memory while it waits for the simulator.

Inside a run the line has already started, the two flags change nothing. Outside one, `fm-sim run` without them refuses `infinitary-load-axi run` in its command or a script it runs, and inside a lease it refuses the flags too, so two runs never wait on each other.

Use `bin/fm-sim shutdown` in place of `xcrun simctl shutdown`. `fm-sim status` changes nothing; it shows who holds the lease and uses the device.

## A temporary iPad

```sh
bin/fm-sim temp [--type <model>] -- <command>
```

`fm-sim temp` works in place of `run`, never `simctl create`: it waits for the same lease, makes an iPad on the newest installed iOS runtime (it downloads none), runs the command, and deletes the iPad when the command succeeds, fails or is stopped. The command finds its udid in `FM_SIM_UDID` and in place of `{udid}` in its arguments. The iPad is not booted for it.

If a run is killed outright, the next `run` or `temp`, or `bin/fm-sim sweep`, deletes the temporary iPad it left. Inside an Infinitary task, that sweep is also registered as a task-close stop. It deletes only simulators it made and never erases one.

## Changing `simctl` calls

After changing `fm-sim`'s `simctl` calls, run:

```sh
FM_SIM_REAL=1 go test -run RealSimctl ./internal/simlease/
```

That test makes and deletes one real iPad.
