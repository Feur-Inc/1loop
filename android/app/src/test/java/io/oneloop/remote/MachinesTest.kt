// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONArray
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class MachinesTest {
    private val machines = parseMachines(JSONArray("""[{"id":"ssh-1","label":"Host","projects":"~/dev"},{"label":"no id"},{"id":"ssh-2"}]"""))

    @Test
    fun readsTheServersMachines() {
        assertEquals(listOf(SshMachine("ssh-1", "Host", "~/dev"), SshMachine("ssh-2", "ssh-2", "")), machines)
        assertEquals(emptyList<SshMachine>(), parseMachines(null))
    }

    @Test
    fun namesTheMachineOfAProject() {
        val projectMachines = mapOf("/home/mopi/dev/app" to "ssh-1", "/home/mopi/dev/gone" to "ssh-9")
        assertEquals("Host", projectMachine(machines, projectMachines, "/home/mopi/dev/app")?.label)
        assertNull(projectMachine(machines, projectMachines, "/projects/app"))
        assertNull(projectMachine(machines, projectMachines, null))
        assertEquals("a removed SSH machine", projectMachine(machines, projectMachines, "/home/mopi/dev/gone")?.label)
    }

    @Test
    fun marksTheSshProjectsOfEveryTarget() {
        val onHost = "ssh:ssh-1|/srv/app"
        val desk = LinkedTarget("desk", "Desk", TargetKind.Desktop)
        val listing = TargetListing(listOf("/srv/app", onHost), machines = machinesByProject(machines, mapOf(onHost to "ssh-1")))
        // The open target, and another one: the same mark, only on the machine's project.
        for (open in listOf("desk", null)) {
            val group = targetGroups(listOf(desk), open, null, mapOf("desk" to listing), emptyMap(), emptyMap()).single()
            assertEquals("SSH: Host", group.sshMark(onHost))
            assertNull(group.sshMark("/srv/app"))
        }
        // Offline: only the projects' names are left.
        val offline = targetGroups(listOf(desk), null, null, emptyMap(), emptyMap(), mapOf("desk" to listOf("/srv/app", onHost))).single()
        assertEquals("SSH", offline.sshMark(onHost))
        assertNull(offline.sshMark("/srv/app"))
    }

    @Test
    fun saysWhereAProjectIs() {
        assertEquals("/projects/app", projectPlace("/projects/app", null))
        assertEquals("/srv/app · on Host", projectPlace("/srv/app", machines[0]))
        assertEquals("/srv/app · on Host", projectPlace("ssh:ssh-1|/srv/app", machines[0]))
        assertEquals("app", projectName("ssh:ssh-1|/srv/app"))
    }
}
