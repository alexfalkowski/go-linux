// SPDX-License-Identifier: GPL-2.0
/* Test-only device-memory provider for a disposable VM. */

#include <linux/atomic.h>
#include <linux/cgroup_dmem.h>
#include <linux/fs.h>
#include <linux/miscdevice.h>
#include <linux/module.h>
#include <linux/version.h>

#define CHARGE_BYTES 4096
#define CHARGE_SLOTS 4

static struct dmem_cgroup_region *region;
static atomic_t slots = ATOMIC_INIT(CHARGE_SLOTS);

static int fixture_open(struct inode *inode, struct file *file)
{
	struct dmem_cgroup_pool_state *pool;
	int err;

	if (atomic_dec_if_positive(&slots) < 0)
		return -ENOSPC;

	err = dmem_cgroup_try_charge(region, CHARGE_BYTES, &pool, NULL);
	if (err) {
		atomic_inc(&slots);
		return err;
	}
	file->private_data = pool;
	return 0;
}

static int fixture_release(struct inode *inode, struct file *file)
{
	dmem_cgroup_uncharge(file->private_data, CHARGE_BYTES);
	atomic_inc(&slots);
	return 0;
}

static const struct file_operations fixture_operations = {
	.owner = THIS_MODULE,
	.open = fixture_open,
	.release = fixture_release,
};

static struct miscdevice fixture_device = {
	.minor = MISC_DYNAMIC_MINOR,
	.name = "go-linux-dmem",
	.fops = &fixture_operations,
	.mode = 0600,
};

static int __init fixture_init(void)
{
	int err;

#if LINUX_VERSION_CODE >= KERNEL_VERSION(7, 3, 0)
	const struct dmem_cgroup_init init = {
		.size = CHARGE_BYTES * CHARGE_SLOTS,
	};

	region = dmem_cgroup_register_region(&init, "go-linux/fixture");
#else
	region = dmem_cgroup_register_region(CHARGE_BYTES * CHARGE_SLOTS, "go-linux/fixture");
#endif
	if (IS_ERR(region))
		return PTR_ERR(region);
	if (!region)
		return -EOPNOTSUPP;

	err = misc_register(&fixture_device);
	if (err)
		dmem_cgroup_unregister_region(region);
	return err;
}

static void __exit fixture_exit(void)
{
	misc_deregister(&fixture_device);
	dmem_cgroup_unregister_region(region);
}

module_init(fixture_init);
module_exit(fixture_exit);

MODULE_DESCRIPTION("Disposable go-linux device-memory cgroup test fixture");
MODULE_LICENSE("GPL");
