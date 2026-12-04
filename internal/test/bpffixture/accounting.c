//go:build ignore

// Linux BTF map definitions. No host headers or kernel BTF are required.
#define SEC(name) __attribute__((section(name), used))
#define UINT(name, value) int (*name)[value]
#define TYPE(name, value) value *name

enum map_type {
	hash = 1,
	array = 2,
	percpu_hash = 5,
	percpu_array = 6,
};

typedef unsigned int u32;
typedef unsigned long long u64;

struct {
	UINT(type, percpu_array);
	UINT(max_entries, 2);
	TYPE(key, u32);
	TYPE(value, u64);
#ifdef PINNED
	UINT(pinning, 1);
#endif
} packets SEC(".maps");

#define MAP(name, kind)                        \
	struct {                               \
		UINT(type, kind);              \
		UINT(max_entries, 4);          \
		TYPE(key, u32);                \
		TYPE(value, u32);              \
	} name SEC(".maps")

MAP(plain_hash, hash);
MAP(plain_array, array);
MAP(cpu_hash, percpu_hash);

char _license[] SEC("license") = "GPL";

#ifdef REJECTED

SEC("cgroup_skb/ingress")
int rejected(void *skb)
{
	// The first argument remains unused. The kernel rejects scalar dereference.
	asm volatile("r0 = 0; r0 = *(u32 *)(r0 + 0)" ::: "r0");
	return 1;
}

#else

// Linux BPF_FUNC_map_lookup_elem, used only in the compiled test fixture.
static void *(*const lookup)(void *map, const void *key) = (void *)1;

static __attribute__((always_inline)) int count(u32 key)
{
	u64 *value = lookup(&packets, &key);
	if (value)
		*value += 1;
	return 1;
}

SEC("cgroup_skb/ingress")
int incoming(void *skb)
{
	return count(0);
}

SEC("cgroup_skb/egress")
int outgoing(void *skb)
{
	return count(1);
}

#endif
