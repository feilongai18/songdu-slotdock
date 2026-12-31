package main

import "slices"

// place is called under the center's write lock. Reservations include stopped
// instances, while archived records no longer consume CPU or memory.
func (s *Center) place(v, t, p Item) (Item, error) {
	where := `status='online' and (id=? or exists(select 1 from exits x where x.proxy=? and x.address=? and x.node=items.id and x.checked>?))`
	args := []any{p.Node, p.ID, p.IP, now() - 86400000}
	if v.Node != "" && v.Node != "auto" {
		where += " and id=?"
		args = append(args, v.Node)
	}
	if v.Region != "" {
		where += " and json_extract(data,'$.Region')=?"
		args = append(args, v.Region)
	}
	if v.Label != "" {
		where += " and json_extract(data,'$.Label')=?"
		args = append(args, v.Label)
	}
	candidates := s.match("nodes", where+" order by id", args...)
	var winner Item
	memScore, cpuScore := -1.0, -1.0
	reason := "出口还未在该节点核验，或节点不可用"
	for _, n := range candidates {
		if !s.live(n) || !s.hasChannel(n) || n.Memory < 1 || n.CPU < 1 {
			continue
		}
		if t.Arch != "multi" && n.Arch != t.Arch {
			reason = "镜像与节点架构不匹配"
			continue
		}
		if len(n.Hosts) > 0 && !slices.Contains(n.Hosts, t.ID) {
			reason = "模板不在节点允许范围"
			continue
		}
		if !s.lab && len(t.Digests) > 0 && t.Digests[n.Arch] == "" {
			reason = "该架构尚未试运行"
			continue
		}
		if v.Disk > 0 && n.Disk > 0 && v.Disk > s.budget(n) {
			reason = "磁盘空间不足"
			continue
		}
		usedCPU, usedMem, _ := s.capacity(n.ID)
		usedCPU += int(n.ReserveCPU)
		usedMem += int(n.ReserveMB)
		leftCPU, leftMem := n.CPU-usedCPU-v.CPU, n.Memory-usedMem-v.Memory
		if leftCPU < 0 || leftMem < 0 {
			reason = "节点可用 CPU 或内存不足"
			continue
		}
		mem, cpu := float64(leftMem)/float64(n.Memory), float64(leftCPU)/float64(n.CPU)
		if mem > memScore || mem == memScore && cpu > cpuScore {
			winner = n
			memScore = mem
			cpuScore = cpu
		}
	}
	if winner.ID == "" {
		return winner, problem("%s", reason)
	}
	return winner, nil
}
