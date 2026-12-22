/*
 * Chaos-only legacy executable. DNS responses and netstat rows are supplied
 * by the router model. An actual process gives the guard an authentic PID
 * and /proc/PID/exe, not a fake readlink or a shell interpreter's executable.
 */
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

int main(int argc, char **argv)
{
    if (argc == 2 && strcmp(argv[1], "--fixture-idle") == 0) {
        puts("ready");
        fflush(stdout);
        for (;;)
            pause();
    }

    if (access("/emu/fault-agh-broken", F_OK) == 0) {
        FILE *log = fopen("/emu/crash.log", "a");
        if (log == NULL)
            return 1;
        fputs("AdGuardHome\n", log);
        fclose(log);
        raise(SIGILL);
        return 1;
    }
    puts("AdGuard Home, version v0.107.0");
    return 0;
}
